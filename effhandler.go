// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"errors"
	"slices"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
)

// DefaultEffPendingDataLimit bounds copied inbound data retained per
// connection while an effect protocol is suspended on a non-receive effect.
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
// [cove.SuspensionView.ResumeWith] to advance LastDataAt, while control
// completions (written, close, connect) use [cove.SuspensionView.Resume]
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
// operation or return. [kont.StepExpr] exposes that result. Building
// subsequent protocol steps can allocate closures.
//
// This protocol echoes one read and then closes the connection.
//
//	protocol := func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
//		return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
//			return urex.SendThen(conn, data, urex.PerformClose(conn))
//		})
//	}
//	handler := urex.NewEffHandler(nil, protocol)
type EffHandler struct {
	NoopHandler
	rt                  *protocolRuntime
	protocol            func(Conn, *Runtime) kont.Eff[struct{}]
	conns               map[Conn]*connCont
	guard               ConnReqExpr
	maxPendingDataBytes int
}

type waitKind uint8

const (
	waitNone waitKind = iota
	waitData
	waitWritten
	waitClose
	waitConnect
)

// connCont holds a contextualized suspended computation and the event
// that will resume it. The [ConnSuspensionView] threads a [ConnContext]
// through suspension/resume boundaries via [cove.SuspensionView].
type connCont struct {
	sv               ConnSuspensionView
	admission        *connSendState
	waitKind         waitKind
	waitConn         Conn
	waitReceipt      sendReceipt
	pendingData      [][]byte
	pendingDataBytes int
}

// EffOption configures an [EffHandler].
type EffOption func(*EffHandler)

// WithEffGuard sets a [ConnRequirement] that must hold before any
// resumption. If the guard fails, the continuation is discarded and
// the connection closed. This implements rule-gated resumption at
// the suspension boundary rather than only at the event edge.
func WithEffGuard(req ConnRequirement) EffOption {
	return func(h *EffHandler) { h.guard = reifyConnRequirement(req) }
}

// WithEffGuardExpr sets an Expr-world [ConnReqExpr] that must hold
// before any resumption. Expr-world requirements are composable via
// [cove.ExprAll], [cove.ExprAny], [cove.ExprNot] and transportable
// via [cove.ExprPullback]. If the guard fails, the continuation is
// discarded and the connection closed.
func WithEffGuardExpr(req ConnReqExpr) EffOption {
	return func(h *EffHandler) { h.guard = req }
}

// WithEffPendingDataLimit sets the maximum copied inbound data retained for
// one connection while its protocol waits for a write, close, or connect
// completion. The limit must be positive. Zero-length events consume one byte
// of accounting capacity so the queue remains bounded by both memory and event
// count.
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
		rt:                  &protocolRuntime{rt: rt},
		protocol:            protocol,
		conns:               make(map[Conn]*connCont),
		maxPendingDataBytes: DefaultEffPendingDataLimit,
	}
	applyOptions(opts, func(opt EffOption) { opt(h) })
	return h
}

func (h *EffHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *EffHandler) runtimeOwner() (*Runtime, bool) {
	if h == nil || h.rt == nil {
		return nil, false
	}
	return h.rt.get(), true
}

func (h *EffHandler) runtime() *Runtime { return h.rt.get() }

// HandleAccept starts one protocol per accepted connection even when several
// paths in the runtime graph reach this handler. Standalone callers should
// deliver each accept once. A repeated call preserves a suspended protocol.
// With a bound runtime, closing conn in the factory prevents the returned
// computation from running, even if the descriptor has already been reused.
// When a guard is set, the initial suspension is gated via
// [cove.CheckSuspensionExpr]. If the guard fails, the computation is
// discarded and the connection closed before entering the effect loop.
func (h *EffHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	if !firstProtocolAccept(h.rt, conn, h.conns) {
		return
	}
	rt := h.runtime()
	admission := connAdmission(rt, conn)
	eff := h.protocol(conn, rt)
	// Reify runs application code up to the first operation or return.
	if !connDispatchContinues(rt, conn, admission) {
		return
	}
	connCtx := NewConnContext(conn, listener)
	_, susp := kont.StepExpr(kont.Reify(eff))
	if susp == nil {
		closeConnAdmission(ctx, rt, conn, admission)
		return
	}
	if !connDispatchContinues(rt, conn, admission) {
		susp.Discard()
		return
	}
	sv, ok := cove.CheckSuspensionExpr(connCtx, susp, h.guard)
	if !ok {
		susp.Discard()
		h.reportError(ctx, &GuardViolation{Conn: conn, Failed: "eff accept guard"})
		closeConnAdmission(ctx, rt, conn, admission)
		return
	}
	cc := &connCont{sv: sv, admission: admission}
	h.stepEffects(ctx, cc)
	if cc.sv.Suspension == nil {
		closeConnAdmission(ctx, rt, conn, admission)
	}
}

// HandleData resumes a protocol waiting for data on conn.
func (h *EffHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	cc := h.conns[conn]
	if cc == nil || cc.sv.Suspension == nil {
		return
	}
	if cc.waitKind != waitData || len(cc.pendingData) != 0 {
		if !h.queuePendingData(cc, data) {
			h.abort(ctx, cc, ErrEffPendingDataFull, conn, true)
			return
		}
		if cc.waitKind != waitData {
			return
		}
		if h.drainPendingData(ctx, cc) {
			closeConnAdmission(ctx, h.runtime(), conn, cc.admission)
		}
		return
	}
	owned := append([]byte(nil), data...)
	completed := h.resumeOnProgress(ctx, cc, owned)
	if !completed && cc.sv.Suspension != nil {
		completed = h.drainPendingData(ctx, cc)
	}
	if completed {
		closeConnAdmission(ctx, h.runtime(), conn, cc.admission)
	}
}

// HandleDisconnect discards suspended work for conn unless it awaits close
// completion. A close waiter remains for [EffHandler.HandleClose].
func (h *EffHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.finalizeDisconnect(conn)
}

func (h *EffHandler) finalizeDisconnect(conn Conn) {
	h.rt.retireAccept(conn)
	cc := h.conns[conn]
	if cc == nil || cc.sv.Suspension == nil {
		return
	}
	if cc.waitKind == waitClose {
		return
	}
	h.discard(cc)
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
	if cc == nil || cc.sv.Suspension == nil || cc.waitKind != waitClose {
		return
	}
	if !h.checkGuard(ctx, cc) {
		return
	}
	h.clearWait(cc)
	_, cc.sv = cc.sv.Resume(struct{}{})
	h.clearPendingData(cc)
	if cc.sv.Suspension != nil {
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
	cc := h.conns[conn]
	if cc == nil || cc.sv.Suspension == nil || cc.waitKind != waitWritten {
		return
	}
	if cc.waitReceipt != 0 {
		rt := h.runtime()
		if rt == nil || !rt.writtenCompletion.matches(h, cc) {
			return
		}
		// Consume the offer before a guard or continuation can run.
		n = rt.writtenCompletion.written
		rt.writtenCompletion.receipt = 0
	}
	if h.resumeAndDrain(ctx, cc, n) {
		closeConnAdmission(ctx, h.runtime(), conn, cc.admission)
	}
}

// HandleConnect resumes a protocol waiting for connect completion on conn.
func (h *EffHandler) HandleConnect(ctx context.Context, conn Conn) {
	cc := h.conns[conn]
	if cc == nil || cc.sv.Suspension == nil || cc.waitKind != waitConnect {
		return
	}
	if h.resumeAndDrain(ctx, cc, conn) || cc.sv.Suspension == nil {
		closeConnAdmission(ctx, h.runtime(), conn, cc.admission)
	}
}

func (h *EffHandler) clearWait(cc *connCont) {
	switch cc.waitKind {
	case waitData, waitWritten, waitClose, waitConnect:
		if current, ok := h.conns[cc.waitConn]; ok && current == cc {
			delete(h.conns, cc.waitConn)
		}
	}
	cc.waitKind = waitNone
	cc.waitReceipt = 0
}

func (h *EffHandler) awaitConn(cc *connCont, conn Conn, kind waitKind) {
	h.awaitConnReceipt(cc, conn, kind, 0)
}

func (h *EffHandler) awaitConnReceipt(cc *connCont, conn Conn, kind waitKind, receipt sendReceipt) {
	h.clearWait(cc)
	cc.waitKind = kind
	cc.waitConn = conn
	cc.waitReceipt = receipt
	h.conns[conn] = cc
}

func (h *EffHandler) discard(cc *connCont) {
	if cc == nil {
		return
	}
	h.clearWait(cc)
	h.clearPendingData(cc)
	if cc.sv.Suspension != nil {
		cc.sv.Discard()
		cc.sv.Suspension = nil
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
	h.reportError(ctx, err)
	h.discard(cc)
	if shouldClose {
		closeConnAdmission(ctx, h.runtime(), conn, admission)
	}
}

func (h *EffHandler) continues(cc *connCont) bool {
	if connDispatchContinues(h.runtime(), cc.sv.Ctx.Conn, cc.admission) {
		return true
	}
	h.discard(cc)
	return false
}

// ConnCtx returns the ambient [ConnContext] for a connection managed by
// this EffHandler. Returns the zero value and false if the connection
// has no active continuation.
func (h *EffHandler) ConnCtx(conn Conn) (ConnContext, bool) {
	cc := h.conns[conn]
	if cc == nil || cc.sv.Suspension == nil {
		return ConnContext{}, false
	}
	return cc.sv.Ctx, true
}

// resume advances the suspended computation with value, preserving the
// ambient context. Used for control events (written, connect)
// that do not constitute data progress. It reports whether the
// continuation completed with no further suspension.
func (h *EffHandler) resume(ctx context.Context, cc *connCont, value kont.Resumed) bool {
	if !h.checkGuard(ctx, cc) || !h.continues(cc) {
		return false
	}
	h.clearWait(cc)
	_, sv := cc.sv.Resume(value)
	if sv.Suspension == nil {
		h.clearPendingData(cc)
		cc.sv = ConnSuspensionView{}
		return true
	}
	cc.sv = sv
	h.stepEffects(ctx, cc)
	return cc.sv.Suspension == nil
}

// resumeOnProgress advances the suspended computation with value and
// evolves the ambient context via [evolveLastDataAt]. Used for data
// events that constitute actual progress; the progress-indexed context
// law ensures context mutation only on genuine forward movement. It
// reports whether the continuation completed with no further suspension.
func (h *EffHandler) resumeOnProgress(ctx context.Context, cc *connCont, value kont.Resumed) bool {
	if !h.checkGuard(ctx, cc) || !h.continues(cc) {
		return false
	}
	h.clearWait(cc)
	_, sv := cc.sv.ResumeWith(value, evolveLastDataAt)
	if sv.Suspension == nil {
		h.clearPendingData(cc)
		cc.sv = ConnSuspensionView{}
		return true
	}
	cc.sv = sv
	h.stepEffects(ctx, cc)
	return cc.sv.Suspension == nil
}

// checkGuard validates the ambient ConnContext against the guard
// requirement. Returns true if resumption may proceed. The zero-value
// guard (ExprTrue) always passes, so no guard means no check.
func (h *EffHandler) checkGuard(ctx context.Context, cc *connCont) bool {
	if cove.NeedExpr(cc.sv.Ctx, h.guard) {
		return true
	}
	conn := cc.sv.Ctx.Conn
	h.reportError(ctx, &GuardViolation{
		Conn:   conn,
		Failed: "eff guard",
	})
	h.discard(cc)
	closeConnAdmission(ctx, h.runtime(), conn, cc.admission)
	return false
}

func (h *EffHandler) resumeAndDrain(ctx context.Context, cc *connCont, value kont.Resumed) bool {
	if h.resume(ctx, cc, value) {
		return true
	}
	if cc.sv.Suspension == nil {
		return false
	}
	return h.drainPendingData(ctx, cc)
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
	queued := append([]byte(nil), data...)
	cc.pendingData = append(cc.pendingData, queued)
	cc.pendingDataBytes += cost
	return true
}

func (h *EffHandler) drainPendingData(ctx context.Context, cc *connCont) bool {
	for cc.sv.Suspension != nil && cc.waitKind == waitData && len(cc.pendingData) != 0 {
		data := cc.pendingData[0]
		cc.pendingData[0] = nil
		cc.pendingData = cc.pendingData[1:]
		cc.pendingDataBytes -= pendingDataCost(data)
		if len(cc.pendingData) == 0 {
			cc.pendingData = nil
			cc.pendingDataBytes = 0
		}
		if h.resumeOnProgress(ctx, cc, data) {
			return true
		}
		if cc.sv.Suspension == nil {
			return false
		}
	}
	return false
}

func (h *EffHandler) clearPendingData(cc *connCont) {
	for i := range cc.pendingData {
		cc.pendingData[i] = nil
	}
	cc.pendingData = nil
	cc.pendingDataBytes = 0
}

// stepEffects interprets pending effect operations that can be
// dispatched immediately without waiting for external I/O.
//
// EffHandler owns the interpretation of urex operation signatures. The
// operation structs remain pure request terms, while this handler decides how
// each operation maps to Runtime submission, waiting, rejection, or abort.
//
// Each branch either aborts (clearing the suspension) or arms a wait state that
// pauses the loop until the kernel completion arrives, so the body returns
// after a single dispatch step.
func (h *EffHandler) stepEffects(ctx context.Context, cc *connCont) {
	for cc.sv.Suspension != nil {
		if !h.continues(cc) {
			return
		}
		switch op := cc.sv.Op().(type) {
		case SendDataOp:
			h.dispatchSendData(ctx, cc, op)
			return
		case RecvDataOp:
			h.dispatchRecvData(ctx, cc, op)
			return
		case CloseConnOp:
			h.dispatchCloseConn(ctx, cc, op)
			return
		case AcceptConnOp, DialOp:
			h.rejectCrossConnectionAcquisition(ctx, cc)
			return
		case kont.Throw[ProtocolError]:
			pe := op.Err
			if !h.checkConnAffinity(ctx, cc, pe.Conn) {
				return
			}
			h.abort(ctx, cc, &pe, pe.Conn, true)
			return
		default:
			h.abort(ctx, cc, ErrUnsupportedEffect, cc.sv.Ctx.Conn, true)
			return
		}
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
	if err != nil && !errors.Is(err, ErrWouldBlock) {
		if reported {
			h.discard(cc)
		} else {
			h.abort(ctx, cc, err, op.Conn, true)
		}
		return
	}
	h.awaitConnReceipt(cc, op.Conn, waitWritten, receipt)
}

func (h *EffHandler) dispatchRecvData(ctx context.Context, cc *connCont, op RecvDataOp) {
	if !h.checkConnAffinity(ctx, cc, op.Conn) {
		return
	}
	h.awaitConn(cc, op.Conn, waitData)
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
	h.awaitConn(cc, op.Conn, waitClose)
	if err := rt.Close(op.Conn); err != nil {
		if cc.sv.Suspension == nil || cc.waitKind != waitClose || cc.waitConn != op.Conn {
			h.reportError(ctx, err)
			return
		}
		h.abort(ctx, cc, err, op.Conn, false)
	}
}

func (h *EffHandler) checkConnAffinity(ctx context.Context, cc *connCont, target Conn) bool {
	if cc != nil && target == cc.sv.Ctx.Conn {
		return true
	}
	ambient := Conn(0)
	if cc != nil {
		ambient = cc.sv.Ctx.Conn
	}
	h.abort(ctx, cc, ErrConnectionAffinity, ambient, true)
	return false
}

func (h *EffHandler) rejectCrossConnectionAcquisition(ctx context.Context, cc *connCont) {
	h.abort(ctx, cc, ErrUnsupportedEffect, cc.sv.Ctx.Conn, true)
}

// EffMiddleware creates a [Middleware] that runs a kont.Eff protocol for each
// accepted connection, intercepting data and written events while forwarding
// other events to the next handler. A shared instance starts once per runtime
// admission and forwards each live accept visit to the next handler.
// Suppressing an effect write completion on every path ends the protocol
// and closes the original connection after written delivery.
// If rt is nil during setup, [NewRuntime] binds the middleware automatically
// when the final handler graph is installed.
// If the factory closes the connection in a bound runtime, the middleware
// skips both the returned computation and the next handler's accept callback.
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
	h.eff.HandleAccept(ctx, conn, listener)
	if !admission.live() {
		return
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *effMiddlewareHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := borrowAdmission(h.eff.runtime(), conn)
	h.eff.HandleData(ctx, conn, data)
	if !admission.live() {
		return
	}
	h.next.HandleData(ctx, conn, data)
}

func (h *effMiddlewareHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	admission := borrowAdmission(h.eff.runtime(), conn)
	h.eff.HandleWritten(ctx, conn, n)
	if !admission.live() {
		return
	}
	h.next.HandleWritten(ctx, conn, n)
}

func (h *effMiddlewareHandler) HandleConnect(ctx context.Context, conn Conn) {
	admission := borrowAdmission(h.eff.runtime(), conn)
	h.eff.HandleConnect(ctx, conn)
	if !admission.live() {
		return
	}
	h.next.HandleConnect(ctx, conn)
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
