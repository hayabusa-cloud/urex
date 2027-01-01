// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"slices"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/step"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
)

// DefaultEffPendingDataLimit bounds queued input per connection.
const DefaultEffPendingDataLimit = 1 << 20

// EffHandler bridges kont algebraic effects with the urex event loop.
// Use [NewEffHandler] to supply the protocol before registration.
// Each accepted connection maintains a [ConnSuspensionView], a contextualized
// [kont.Suspension] paired with ambient [ConnContext] via [cove], that
// is advanced when data arrives. The computation yields [SendDataOp],
// [RecvDataOp], and [CloseConnOp], which EffHandler delegates to the [Runtime]
// and resumes when the I/O completes. The computation may abort with
// [ThrowProtocol].
// Normal protocol completion closes the original connection if it is still
// live. A close completion may finish its pure tail; any residual effect is
// discarded with [ErrClosed]. Cleanup never closes a replacement that reuses
// the descriptor.
// Runtime releases suspended state even when Disconnect or Close delivery is
// suppressed. A suppressed Close discards its waiter without resuming the tail.
// If no path delivers a completed effect write, Runtime discards the wait
// and closes its original connection after the root written callback returns.
// The bridge is connection-scoped: it rejects cross-connection acquisition
// effects such as [AcceptConnOp] and [DialOp] because re-binding a live
// continuation onto a different fd would violate the ambient [ConnContext] and
// single-connection ownership invariants.
//
// Context evolves only on genuine data progress (the progress-indexed
// context law): [EffHandler.HandleData] uses
// [step.View.ResumeWith] to advance LastDataAt, while control
// completions (written and close) use [step.View.Resume]
// to preserve context unchanged.
//
// An optional guard requirement can be set via [WithEffGuard] to gate
// resumption: if the ambient [ConnContext] fails the guard before any
// resume, the continuation is discarded and the connection is closed.
// Handlers are invoked on the event loop goroutine only; not safe for
// concurrent use from other goroutines. Suspended continuations are owned by
// the runtime; do not resume them from outside the event loop.
//
// On accept, [kont.Reify] runs the [kont.Eff] protocol to its first
// operation or return. [step.StartExpr] exposes that result. Building
// subsequent protocol steps can allocate closures.
//
// This protocol echoes one read and then closes the connection.
//
//	protocol := func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
//		return urex.RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
//			return urex.SendThen(conn, data, urex.PerformClose(conn))
//		})
//	}
//	handler := urex.NewEffHandler(nil, protocol)
type EffHandler struct {
	NoopHandler
	rt                  *protocolRuntime
	protocol            func(Conn, *Runtime) kont.Eff[struct{}]
	conns               map[Conn]*connCont
	guard               ConnRequirement
	maxPendingDataBytes int
}

// A parked connection's operation determines which callback can answer it.
// The receipt distinguishes successive writes. During a reply the record
// retains its context and queue while the caller holds the suspension.
type connCont struct {
	sv               ConnSuspensionView
	admission        *connSendState
	waitReceipt      sendReceipt
	pendingData      [][]byte
	pendingDataBytes int
}

func (cc *connCont) protocolAdmission() *connSendState { return cc.admission }

func waitingFor[O kont.Op[O, R], R kont.Resumed](cc *connCont) bool {
	if cc == nil {
		return false
	}
	_, ok := step.Match[O](cc.sv)
	return ok
}

// EffOption configures an [EffHandler].
type EffOption func(*EffHandler)

// WithEffGuard sets a [ConnRequirement] that must hold before any
// resumption. If the guard fails, the continuation is discarded and
// the connection closed.
// Omit the option for unrestricted access. A nil requirement panics.
func WithEffGuard(req ConnRequirement) EffOption {
	requireConnCheck(req)
	return func(h *EffHandler) { h.guard = req }
}

// WithEffGuardExpr applies [WithEffGuard] to an expression.
// It panics if req is unset.
// Keep borrowed operands unchanged while the handler is in use.
func WithEffGuardExpr(req ConnReqExpr) EffOption {
	return WithEffGuard(req.Predicate())
}

// WithEffPendingDataLimit sets a positive byte limit on input queued for
// one connection while its protocol waits for a write or close completion
// or handles a reply. Each empty input costs one byte to bound event count.
func WithEffPendingDataLimit(maxBytes int) EffOption {
	if maxBytes <= 0 {
		panic("urex: WithEffPendingDataLimit maxBytes must be positive")
	}
	return func(h *EffHandler) { h.maxPendingDataBytes = maxBytes }
}

// NewEffHandler creates a handler that runs the given protocol
// computation for each accepted connection. The protocol is a kont.Eff
// that describes the connection lifecycle using algebraic effects. If rt is
// nil during setup, [NewRuntime] binds the handler automatically when the
// final handler graph is installed.
func NewEffHandler(rt *Runtime, protocol func(Conn, *Runtime) kont.Eff[struct{}], opts ...EffOption) *EffHandler {
	h := &EffHandler{
		guard:               cove.True[ConnContext](),
		rt:                  &protocolRuntime{rt: rt},
		protocol:            protocol,
		conns:               make(map[Conn]*connCont),
		maxPendingDataBytes: DefaultEffPendingDataLimit,
	}
	applyOptions(opts, func(opt EffOption) { opt(h) })
	return h
}

func (h *EffHandler) bindRuntime(rt *Runtime) { h.rt.bind(rt, h.conns) }
func (h *EffHandler) runtimeOwner() (*Runtime, bool) {
	if h == nil || h.rt == nil {
		return nil, false
	}
	return h.rt.get(), true
}

func (h *EffHandler) runtime() *Runtime { return h.rt.get() }

// HandleAccept starts one protocol per accepted connection even when several
// paths in the runtime graph reach this handler. Standalone callers should
// deliver each accept once. A repeated call preserves a running or parked
// protocol. If conn disconnects or HandleStop runs during the factory, the
// handler skips the returned computation even if the descriptor is reused.
// Calling [Runtime.Stop] during dispatch defers teardown.
// The first suspension is checked with [step.View.PendingIf].
// If the guard fails, the computation is discarded and the connection
// closed before entering the effect loop.
func (h *EffHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	h.accept(ctx, conn, listener)
}

// accept tells the middleware whether the original event can continue.
func (h *EffHandler) accept(ctx context.Context, conn Conn, listener Listener) bool {
	turn, action := h.rt.begin(conn, h.conns)
	if action != startProtocol {
		return action == repeatAccept
	}
	eff := h.protocol(conn, turn.rt)
	if !turn.live() {
		turn.leave()
		return false
	}
	// Reify can retire the connection before its first suspension.
	connCtx := NewConnContext(conn, listener)
	_, sv := step.StartExpr(connCtx, kont.Reify(eff))
	if sv.Completed() {
		if !turn.leave() {
			return false
		}
		closeConnAdmission(ctx, turn.rt, conn, turn.admission)
		return true
	}
	allowed := turn.live() && sv.PendingIf(h.guard)
	if !turn.leave() || !connDispatchContinues(turn.rt, conn, turn.admission) {
		sv.Discard()
		return false
	}
	if !allowed {
		sv.Discard()
		h.reportError(ctx, &GuardViolation{Conn: conn, Failed: "eff accept guard"})
		closeConnAdmission(ctx, turn.rt, conn, turn.admission)
		return true
	}
	cc := &connCont{sv: sv, admission: turn.admission}
	h.stepEffects(ctx, cc)
	if cc.sv.Completed() {
		closeConnAdmission(ctx, turn.rt, conn, turn.admission)
	}
	return true
}

// HandleData delivers a copy of data to the next receive on conn, preserving
// the distinction between nil and a non-nil empty slice. While a receive or
// write reply is being checked or delivered, nested input queues in order.
func (h *EffHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	h.data(ctx, conn, data)
}

func (h *EffHandler) data(ctx context.Context, conn Conn, data []byte) bool {
	cc := h.conns[conn]
	if cc == nil || !protocolInputLive(cc.admission) {
		return true
	}
	receiving := waitingFor[RecvDataOp](cc)
	if !receiving || len(cc.pendingData) != 0 {
		if !h.queuePendingData(cc, data) {
			h.abort(ctx, cc, ErrEffPendingDataFull, conn, true)
			return true
		}
		if !receiving {
			return true
		}
		data = cc.takePendingData()
	} else {
		data = slices.Clone(data)
	}
	return h.resumeAndDrain(ctx, cc, data)
}

// HandleDisconnect discards suspended work for conn unless it awaits close
// completion. A close waiter remains for [EffHandler.HandleClose].
func (h *EffHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.finalizeDisconnect(conn)
}

func (h *EffHandler) finalizeDisconnect(conn Conn) {
	h.rt.retireAccept(conn)
	cc := h.conns[conn]
	if cc == nil {
		delete(h.conns, conn) // Retire a running turn.
	} else if !waitingFor[CloseConnOp](cc) {
		h.discard(cc)
	}
}

func (h *EffHandler) finalizeClose(conn Conn, admission *connSendState) {
	if cc := h.conns[conn]; cc != nil && cc.admission == admission {
		h.discard(cc)
	}
}

// HandleClose resumes a protocol waiting for close completion on fd. Its pure
// tail may finish; a residual effect is discarded and reported as [ErrClosed].
func (h *EffHandler) HandleClose(ctx context.Context, fd int32) {
	conn := Conn(fd)
	cc := h.conns[conn]
	if !waitingFor[CloseConnOp](cc) {
		return
	}
	v, _ := h.takeGuarded(ctx, cc)
	if v.Completed() {
		return
	}
	h.clearWait(cc)
	_, cc.sv = v.Resume(struct{}{})
	h.clearPendingData(cc)
	if !cc.sv.Completed() {
		// The old admission has retired. Do not dispatch a successor effect
		// through a descriptor that may already belong to another connection.
		h.abort(ctx, cc, ErrClosed, 0, false)
	} else {
		cc.sv = ConnSuspensionView{}
	}
}

// HandleStop discards all suspended protocols and clears internal state.
func (h *EffHandler) HandleStop(ctx context.Context) {
	for _, cc := range h.conns {
		h.discard(cc)
	}
	clear(h.conns)
}

// An effect write is offered to the entire handler graph. Its queue slot
// can already hold another send when the first handler sees the offer.
type effectWrite struct {
	handler   *EffHandler
	receipt   sendReceipt
	admission *connSendState
	written   int
}

func (w *effectWrite) matches(h *EffHandler, cc *connCont) bool {
	return w.handler == h && w.receipt == cc.waitReceipt && w.admission == cc.admission
}

func (r *Runtime) deliverEffectWrite(ctx context.Context, conn Conn, result effectWrite) {
	// Poll excludes nested completions. Keep the offer live across siblings.
	r.writtenCompletion = result
	r.handler.HandleWritten(ctx, conn, result.written)
	claimed := r.writtenCompletion.receipt == 0
	r.writtenCompletion = effectWrite{}
	if claimed {
		return
	}
	// No later completion can satisfy this wait. Disconnect may already
	// have removed it, or the descriptor may have a new admission.
	h := result.handler
	if cc := h.conns[conn]; cc != nil && result.matches(h, cc) {
		h.discard(cc)
		closeConnAdmission(ctx, r, conn, result.admission)
	}
}

// HandleWritten resumes the matching effect once, using the logical send's
// byte count even if an upstream wrapper changed its callback argument.
func (h *EffHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	h.written(ctx, conn, n)
}

func (h *EffHandler) written(ctx context.Context, conn Conn, n int) bool {
	cc := h.conns[conn]
	if !waitingFor[SendDataOp](cc) || !protocolInputLive(cc.admission) {
		return true
	}
	if cc.waitReceipt != 0 {
		rt := h.runtime()
		if rt == nil || !rt.writtenCompletion.matches(h, cc) {
			return true
		}
		// Consume the offer before a guard or continuation can run.
		n = rt.writtenCompletion.written
		rt.writtenCompletion.receipt = 0
	}
	return h.resumeAndDrain(ctx, cc, n)
}

func (h *EffHandler) clearWait(cc *connCont) {
	conn := cc.sv.Ask().Conn
	if h.conns[conn] == cc {
		delete(h.conns, conn)
	}
	cc.waitReceipt = 0
}

func (h *EffHandler) park(cc *connCont, receipt sendReceipt) {
	cc.waitReceipt = receipt
	h.conns[cc.sv.Ask().Conn] = cc
}

func (h *EffHandler) discard(cc *connCont) {
	if cc == nil {
		return
	}
	h.clearWait(cc)
	h.clearPendingData(cc)
	if !cc.sv.Completed() {
		cc.sv.Discard()
		cc.sv = ConnSuspensionView{}
	}
}

func (h *EffHandler) reportError(ctx context.Context, err error) {
	rt := h.runtime()
	if err == nil || rt == nil {
		return
	}
	rt.handler.HandleError(ctx, err)
}

func (h *EffHandler) abort(ctx context.Context, cc *connCont, err error, conn Conn, shouldClose bool) {
	var admission *connSendState
	if cc != nil {
		admission = cc.admission
	}
	h.discard(cc)
	h.reportError(ctx, err)
	if shouldClose {
		closeConnAdmission(ctx, h.runtime(), conn, admission)
	}
}

func (h *EffHandler) continues(cc *connCont) bool {
	if connDispatchContinues(h.runtime(), cc.sv.Ask().Conn, cc.admission) {
		return true
	}
	h.discard(cc)
	return false
}

// ConnCtx returns the [ConnContext] of a parked operation. It remains
// available during the reply guard and while a receive or write resumes.
// The new data timestamp takes effect when the receive returns.
func (h *EffHandler) ConnCtx(conn Conn) (ConnContext, bool) {
	cc := h.conns[conn]
	if cc == nil {
		return ConnContext{}, false
	}
	return cc.sv.Ask(), true
}

// takeGuarded reserves the wait before invoking the guard. A nested event
// can still observe the context and queue input. The bool reports whether
// the original middleware event is still current.
func (h *EffHandler) takeGuarded(ctx context.Context, cc *connCont) (ConnSuspensionView, bool) {
	v := cc.sv
	conn := v.Ask().Conn
	cc.sv.Suspension = nil
	allowed := v.PendingIf(h.guard)
	if h.conns[conn] != cc {
		v.Discard()
		return ConnSuspensionView{}, false
	}
	if !allowed {
		v.Discard()
		h.abort(ctx, cc, &GuardViolation{Conn: conn, Failed: "eff guard"}, conn, true)
		return ConnSuspensionView{}, true
	}
	return v, true
}

// resumeAndDrain consumes the current reply and any queued input requested
// by successive receives. Each wait determines how its own context evolves.
// Return false when a nested callback retired the original event.
func (h *EffHandler) resumeAndDrain(ctx context.Context, cc *connCont, value kont.Resumed) bool {
	conn := cc.sv.Ask().Conn
	for {
		v, current := h.takeGuarded(ctx, cc)
		if v.Completed() {
			return current
		}
		if !h.continues(cc) {
			v.Discard()
			return false
		}
		if _, receive := step.Match[RecvDataOp](v); receive {
			_, cc.sv = v.ResumeWith(value, evolveLastDataAt)
		} else {
			_, cc.sv = v.Resume(value)
		}
		if h.conns[conn] != cc {
			h.discard(cc)
			return false
		}
		h.clearWait(cc)
		if cc.sv.Completed() {
			h.clearPendingData(cc)
			cc.sv = ConnSuspensionView{}
		} else {
			h.stepEffects(ctx, cc)
		}
		if cc.sv.Completed() {
			closeConnAdmission(ctx, h.runtime(), conn, cc.admission)
			return true
		}
		if len(cc.pendingData) == 0 || !waitingFor[RecvDataOp](cc) {
			return true
		}
		value = cc.takePendingData()
	}
}

func pendingDataCost(data []byte) int {
	if len(data) == 0 {
		return 1
	}
	return len(data)
}

func (h *EffHandler) queuePendingData(cc *connCont, data []byte) bool {
	cost := pendingDataCost(data)
	if cost > h.maxPendingDataBytes-cc.pendingDataBytes {
		return false
	}
	cc.pendingData = append(cc.pendingData, slices.Clone(data))
	cc.pendingDataBytes += cost
	return true
}

func (cc *connCont) takePendingData() []byte {
	data := cc.pendingData[0]
	cc.pendingData[0] = nil
	cc.pendingData = cc.pendingData[1:]
	cc.pendingDataBytes -= pendingDataCost(data)
	if len(cc.pendingData) == 0 {
		cc.pendingData = nil
	}
	return data
}

func (h *EffHandler) clearPendingData(cc *connCont) {
	clear(cc.pendingData)
	cc.pendingData = nil
	cc.pendingDataBytes = 0
}

// stepEffects dispatches one operation. It either arms the next wait or
// aborts the protocol. Only a receive can consume queued input immediately.
func (h *EffHandler) stepEffects(ctx context.Context, cc *connCont) {
	if cc.sv.Completed() || !h.continues(cc) {
		return
	}
	switch op := cc.sv.Op().(type) {
	case SendDataOp:
		h.dispatchSendData(ctx, cc, op)
	case RecvDataOp:
		h.dispatchRecvData(ctx, cc, op)
	case CloseConnOp:
		h.dispatchCloseConn(ctx, cc, op)
	case kont.Throw[ProtocolError]:
		pe := op.Err
		if h.checkConnAffinity(ctx, cc, pe.Conn) {
			h.abort(ctx, cc, &pe, pe.Conn, true)
		}
	default:
		// Connection-scoped handlers cannot acquire other connections.
		h.abort(ctx, cc, ErrUnsupportedEffect, cc.sv.Ask().Conn, true)
	}
}

func (h *EffHandler) dispatchSendData(ctx context.Context, cc *connCont, op SendDataOp) {
	if !h.checkConnAffinity(ctx, cc, op.Conn) {
		return
	}
	rt := h.runtime()
	if rt == nil {
		h.abort(ctx, cc, ErrNotStarted, 0, false)
		return
	}
	receipt, err, reported := rt.send(op.Conn, op.Data, h)
	if err != nil && !iox.IsWouldBlock(err) {
		if reported {
			h.discard(cc)
		} else {
			h.abort(ctx, cc, err, op.Conn, true)
		}
		return
	}
	h.park(cc, receipt)
}

func (h *EffHandler) dispatchRecvData(ctx context.Context, cc *connCont, op RecvDataOp) {
	if !h.checkConnAffinity(ctx, cc, op.Conn) {
		return
	}
	h.park(cc, 0)
}

func (h *EffHandler) dispatchCloseConn(ctx context.Context, cc *connCont, op CloseConnOp) {
	if !h.checkConnAffinity(ctx, cc, op.Conn) {
		return
	}
	rt := h.runtime()
	if rt == nil {
		h.abort(ctx, cc, ErrNotStarted, 0, false)
		return
	}
	h.park(cc, 0)
	if err := rt.Close(op.Conn); err != nil {
		if h.conns[op.Conn] != cc {
			h.reportError(ctx, err)
			return
		}
		h.abort(ctx, cc, err, op.Conn, false)
	}
}

func (h *EffHandler) checkConnAffinity(ctx context.Context, cc *connCont, target Conn) bool {
	if cc != nil && target == cc.sv.Ask().Conn {
		return true
	}
	ambient := Conn(0)
	if cc != nil {
		ambient = cc.sv.Ask().Conn
	}
	h.abort(ctx, cc, ErrConnectionAffinity, ambient, true)
	return false
}

// EffMiddleware creates a [Middleware] that runs a kont.Eff protocol for each
// accepted connection, intercepting data and written events while forwarding
// other events to the next handler. A shared instance starts once per runtime
// admission and forwards each live accept visit to the next handler.
// Suppressing an effect write completion on every path ends the protocol
// and closes the original connection after written delivery.
// If rt is nil during setup, [NewRuntime] binds the middleware automatically
// when the final handler graph is installed.
// If this connection retires or HandleStop runs during the factory, the
// middleware skips the computation and the downstream accept. Calling
// [Runtime.Stop] during dispatch defers teardown. If a continuation retires
// the protocol, the middleware drops its next wait and the triggering event.
// The option list is copied now and applied to each fresh handler.
func EffMiddleware(rt *Runtime, protocol func(Conn, *Runtime) kont.Eff[struct{}], opts ...EffOption) Middleware {
	opts = slices.Clone(opts)
	return func(next Handler) Handler {
		eff := NewEffHandler(rt, protocol)
		for _, opt := range opts {
			opt(eff)
		}
		return &effMiddlewareHandler{
			delegatingHandler: delegatingHandler{next: next},
			eff:               eff,
		}
	}
}

type effMiddlewareHandler struct {
	delegatingHandler
	eff *EffHandler
}

func (h *effMiddlewareHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	admission := borrowAdmission(h.eff.runtime(), conn)
	if !h.eff.accept(ctx, conn, listener) || !admission.live() {
		return
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *effMiddlewareHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := borrowAdmission(h.eff.runtime(), conn)
	if !h.eff.data(ctx, conn, data) || !admission.live() {
		return
	}
	h.next.HandleData(ctx, conn, data)
}

func (h *effMiddlewareHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	admission := borrowAdmission(h.eff.runtime(), conn)
	if !h.eff.written(ctx, conn, n) || !admission.live() {
		return
	}
	h.next.HandleWritten(ctx, conn, n)
}

func (h *effMiddlewareHandler) HandleConnect(ctx context.Context, conn Conn) {
	if admission := borrowAdmission(h.eff.runtime(), conn); admission.live() {
		h.next.HandleConnect(ctx, conn)
	}
}

func (h *effMiddlewareHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.eff.HandleDisconnect(ctx, conn)
	h.next.HandleDisconnect(ctx, conn)
}

func (h *effMiddlewareHandler) HandleClose(ctx context.Context, fd int32) {
	h.eff.HandleClose(ctx, fd)
	h.next.HandleClose(ctx, fd)
}

func (h *effMiddlewareHandler) HandleStop(ctx context.Context) {
	h.eff.HandleStop(ctx)
	h.next.HandleStop(ctx)
}

// runtimeChildren overrides the inherited [delegatingHandler] default
// because effMiddlewareHandler has two reachable children: the embedded
// [EffHandler] and the wrapped downstream [Handler].
func (h *effMiddlewareHandler) runtimeChildren() []any {
	return []any{h.eff, h.next}
}
