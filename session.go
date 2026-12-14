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
	"code.hybscloud.com/sess"
)

// Session pairs a connection with a [sess.Endpoint] for session-typed
// asynchronous workflow control.
type Session struct {
	conn     Conn
	endpoint *sess.Endpoint
}

// Conn returns the connection handle.
func (s *Session) Conn() Conn { return s.conn }

// Endpoint returns the session endpoint for protocol operations.
func (s *Session) Endpoint() *sess.Endpoint { return s.endpoint }

// SessionMiddleware creates a [Middleware] that pairs each accepted
// connection with a [sess.Endpoint]. The protocol function receives the
// connection handle and the peer endpoint, allowing the protocol to
// describe a full connection lifecycle using sess session-typed effects.
// Several paths to one instance in a runtime graph start the protocol once,
// even if it returns immediately or the guard rejects it. Each live visit
// still forwards the accept. Standalone use must deliver each accept once.
//
// [kont.Reify] runs the returned [kont.Eff] up to its first operation or
// return. [sess.Step] exposes that result. If the factory closes the
// connection in a bound runtime, the middleware skips both the computation
// and the next handler's accept callback.
//
// An optional guard requirement can be set via [WithSessionMwGuard] to gate
// resumption before advancing the session protocol.
// Data and written events are forwarded after advancing or discarding session
// state, provided the same connection admission remains live.
// Session middleware steps the per-connection sess state machine as workflow
// control over connection state and over any data-format protocol supplied by
// another layer; it does not automatically bridge socket payloads into
// sess.Send/sess.Recv traffic, encode a data format, or map sess sends back to
// socket writes. Use [EffMiddleware] or [EffHandler] when the protocol itself
// should drive wire-level socket I/O.
//
// When installed in a Runtime, remaining session state is discarded after the
// root Disconnect callback returns, even if a wrapper suppressed delivery.
// Standalone use must deliver HandleDisconnect or HandleStop for cleanup.
// The option list is copied now and applied to each fresh handler.
func SessionMiddleware(protocol func(conn Conn, peer *sess.Endpoint) kont.Eff[struct{}], opts ...SessionMwOption) Middleware {
	opts = slices.Clone(opts)
	return func(next Handler) Handler {
		h := &sessionHandler{
			delegatingHandler: delegatingHandler{next: next},
			rt:                new(protocolRuntime),
			protocol:          protocol,
			sessions:          make(map[Conn]*sessionState),
		}
		for _, opt := range opts {
			opt(h)
		}
		return h
	}
}

// SessionMwOption configures a [SessionMiddleware].
type SessionMwOption func(*sessionHandler)

// WithSessionMwGuard sets a [ConnRequirement] that must hold before any
// session resumption in the middleware. If the guard fails, the session
// is discarded. Symmetric with [WithSessionGuard] on [SessionHandler].
func WithSessionMwGuard(req ConnRequirement) SessionMwOption {
	return func(h *sessionHandler) { h.guard = reifyConnRequirement(req) }
}

// WithSessionMwGuardExpr sets an Expr-world [ConnReqExpr] that must
// hold before any session resumption in the middleware. Expr-world
// requirements are composable via [cove.ExprAll], [cove.ExprAny],
// [cove.ExprNot]. Symmetric with [WithSessionGuardExpr].
func WithSessionMwGuardExpr(req ConnReqExpr) SessionMwOption {
	return func(h *sessionHandler) { h.guard = req }
}

type sessionState struct {
	driver    *sess.Endpoint
	sv        ConnSuspensionView
	admission *connSendState
}

func (ss *sessionState) start(rt *Runtime, conn Conn, listener Listener, protocol kont.Eff[struct{}]) {
	// The factory has returned. It may have closed conn before Reify
	// can run the first part of the protocol.
	if !connDispatchContinues(rt, conn, ss.admission) {
		return
	}
	expr := kont.Reify(protocol)
	ctx := NewConnContext(conn, listener)
	_, susp := sess.Step(expr)
	ss.observe(rt, ctx, susp)
}

// Initial stepping and a successful resume can both run application code.
// Only expose a fresh suspension to its guard on the original admission.
func (ss *sessionState) observe(rt *Runtime, ctx ConnContext, susp *kont.Suspension[struct{}]) {
	if susp != nil && !connDispatchContinues(rt, ctx.Conn, ss.admission) {
		susp.Discard()
		susp = nil
	}
	ss.sv = cove.ObserveSuspension(ctx, susp)
}

func (ss *sessionState) discard() {
	if ss.sv.Suspension != nil {
		ss.sv.Discard()
		ss.sv = ConnSuspensionView{}
	}
}

// advance returns false only on guard rejection. The caller owns the
// detached session until the protocol ends or an operation blocks.
func (ss *sessionState) advance(progress bool, rt *Runtime, guard ConnReqExpr) bool {
	ctx := ss.sv.Ctx
	if progress {
		ctx = evolveLastDataAt(ctx)
	}
	for ss.sv.Suspension != nil {
		ok := cove.NeedExpr(ss.sv.Ctx, guard)
		if !ok || !connDispatchContinues(rt, ctx.Conn, ss.admission) {
			ss.discard()
			return ok
		}
		_, next, err := sess.Advance(ss.driver, ss.sv.Suspension)
		if err != nil {
			// A blocked attempt keeps both the suspension and its original context.
			if !errors.Is(err, ErrWouldBlock) {
				ss.discard()
			}
			break
		}
		ss.observe(rt, ctx, next)
	}
	return true
}

// sessionCleanup discards the session for a disconnected connection.
func sessionCleanup(sessions map[Conn]*sessionState, conn Conn) {
	if ss := sessions[conn]; ss != nil {
		ss.discard()
		delete(sessions, conn)
	}
}

// sessionShutdown discards all active sessions during shutdown.
func sessionShutdown(sessions map[Conn]*sessionState) {
	for conn := range sessions {
		sessionCleanup(sessions, conn)
	}
}

type sessionHandler struct {
	delegatingHandler
	rt       *protocolRuntime
	protocol func(Conn, *sess.Endpoint) kont.Eff[struct{}]
	sessions map[Conn]*sessionState
	guard    ConnReqExpr
}

func (h *sessionHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	if !firstProtocolAccept(h.rt, conn, h.sessions) {
		h.next.HandleAccept(ctx, conn, listener)
		return
	}
	rt := h.rt.get()
	driver, peer := sess.New()
	ss := sessionState{driver: driver, admission: connAdmission(rt, conn)}
	ss.start(rt, conn, listener, h.protocol(conn, peer))
	if ss.sv.Suspension != nil && !cove.NeedExpr(ss.sv.Ctx, h.guard) {
		ss.discard()
	}
	if !connDispatchContinues(rt, conn, ss.admission) {
		ss.discard()
		return
	}
	if ss.sv.Suspension != nil {
		h.sessions[conn] = new(ss)
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *sessionHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := borrowAdmission(h.rt.get(), conn)
	h.advanceSession(conn, true)
	if admission.live() {
		h.next.HandleData(ctx, conn, data)
	}
}

func (h *sessionHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	admission := borrowAdmission(h.rt.get(), conn)
	h.advanceSession(conn, false)
	if admission.live() {
		h.next.HandleWritten(ctx, conn, n)
	}
}

func (h *sessionHandler) advanceSession(conn Conn, progress bool) {
	ss := h.sessions[conn]
	if ss == nil {
		return
	}
	delete(h.sessions, conn)
	ss.advance(progress, h.rt.get(), h.guard)
	if ss.sv.Suspension != nil {
		h.sessions[conn] = ss
	}
}

func (h *sessionHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *sessionHandler) boundRuntime() *Runtime  { return h.rt.get() }

func (h *sessionHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.finalizeDisconnect(conn)
	h.next.HandleDisconnect(ctx, conn)
}

func (h *sessionHandler) finalizeDisconnect(conn Conn) {
	h.rt.retireAccept(conn)
	sessionCleanup(h.sessions, conn)
}

func (h *sessionHandler) HandleStop(ctx context.Context) {
	sessionShutdown(h.sessions)
	h.next.HandleStop(ctx)
}

// SessionHandler is a standalone handler that runs a session-typed
// protocol per connection. Unlike [SessionMiddleware], it is a terminal
// handler rather than a middleware; it does not forward events.
// Normal protocol completion closes the original connection if it is still
// live. It never closes a replacement that reuses the same descriptor.
// Runtime discards any remaining suspended session state after its root
// Disconnect callback returns, even if a wrapper suppressed delivery.
// Standalone use must deliver HandleDisconnect or HandleStop for cleanup.
// The session protocol is workflow control over connection state and over any
// data-format protocol supplied by another layer, not a wire data-format codec
// or automatic socket-payload bridge.
//
// The protocol receives the connection handle, a [sess.Endpoint] peer,
// and the [Runtime] for submitting I/O. This enables complex async
// handlers that combine session-typed flow control with direct I/O:
//
//	handler := urex.NewSessionHandler(nil,
//	    func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
//	        return sess.Loop(0, func(count int) kont.Eff[kont.Either[int, struct{}]] {
//	            return sess.RecvBind(func(data []byte) kont.Eff[kont.Either[int, struct{}]] {
//	                if len(data) == 0 {
//	                    return kont.Pure[kont.Either[int, struct{}]](kont.Right[int, struct{}](struct{}{}))
//	                }
//	                return sess.SendThen(data,
//	                    kont.Pure[kont.Either[int, struct{}]](kont.Left[int, struct{}](count+1)))
//	            })
//	        })
//	    })
//
// Users write the protocol in the Cont-world ([kont.Eff]) for ergonomic
// composition. The runtime internally converts it to the Expr-world via
// [kont.Reify] and steps it with [kont.StepExpr], achieving
// defunctionalized stepping without per-step closure allocation.
//
// An optional guard requirement can be set via [WithSessionGuard] to gate
// resumption, symmetric with [EffHandler]'s [WithEffGuard].
// Handlers are invoked on the event loop goroutine only; not safe for
// concurrent use from other goroutines. Suspended continuations are owned by
// the runtime; do not resume them from outside the event loop.
type SessionHandler struct {
	NoopHandler
	rt       *protocolRuntime
	protocol func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}]
	sessions map[Conn]*sessionState
	guard    ConnReqExpr
}

// SessionOption configures a [SessionHandler].
type SessionOption func(*SessionHandler)

// WithSessionGuard sets a [ConnRequirement] that must hold before any
// session resumption. If the guard fails, the continuation is discarded
// and the connection closed. Symmetric with [WithEffGuard].
func WithSessionGuard(req ConnRequirement) SessionOption {
	return func(h *SessionHandler) { h.guard = reifyConnRequirement(req) }
}

// WithSessionGuardExpr sets an Expr-world [ConnReqExpr] that must hold
// before any session resumption. Expr-world requirements are composable
// via [cove.ExprAll], [cove.ExprAny], [cove.ExprNot]. Symmetric with
// [WithEffGuardExpr].
func WithSessionGuardExpr(req ConnReqExpr) SessionOption {
	return func(h *SessionHandler) { h.guard = req }
}

// NewSessionHandler creates a handler that runs the given session-typed
// protocol for each accepted connection. If rt is nil during setup,
// [NewRuntime] binds the handler automatically when the final handler graph
// is installed.
func NewSessionHandler(rt *Runtime, protocol func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}], opts ...SessionOption) *SessionHandler {
	h := &SessionHandler{
		rt:       &protocolRuntime{rt: rt},
		protocol: protocol,
		sessions: make(map[Conn]*sessionState),
	}
	applyOptions(opts, func(opt SessionOption) { opt(h) })
	return h
}

func (h *SessionHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *SessionHandler) boundRuntime() *Runtime  { return h.rt.get() }

func (h *SessionHandler) runtime() *Runtime { return h.rt.get() }

// HandleAccept starts the session protocol for conn, checking the guard before
// each session operation. Several paths to this handler in a runtime graph
// share one start. Standalone callers should deliver each accept once. A
// repeated call preserves a suspended session. With a bound runtime, closing
// conn in the factory prevents the returned computation from running.
func (h *SessionHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	if !firstProtocolAccept(h.rt, conn, h.sessions) {
		return
	}
	rt := h.runtime()
	driver, peer := sess.New()
	ss := sessionState{driver: driver, admission: connAdmission(rt, conn)}
	ss.start(rt, conn, listener, h.protocol(conn, peer, rt))
	if !ss.advance(false, rt, h.guard) && rt != nil {
		rt.handler.HandleError(ctx, &GuardViolation{Conn: conn, Failed: "session accept guard"})
	}
	if ss.sv.Suspension == nil {
		closeConnAdmission(ctx, rt, conn, ss.admission)
		return
	}
	h.sessions[conn] = new(ss)
}

// HandleData resumes the session protocol after data progress on conn.
func (h *SessionHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	h.advanceSession(ctx, conn, true)
}

// HandleWritten resumes the session protocol after write completion on conn.
func (h *SessionHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	h.advanceSession(ctx, conn, false)
}

func (h *SessionHandler) advanceSession(ctx context.Context, conn Conn, progress bool) {
	ss := h.sessions[conn]
	if ss == nil {
		return
	}
	// The advancing suspension owns its state until it yields again. Reentrant
	// disconnect must not discard it or remove a replacement session.
	delete(h.sessions, conn)
	rt := h.runtime()
	if !ss.advance(progress, rt, h.guard) && rt != nil {
		rt.handler.HandleError(ctx, &GuardViolation{Conn: conn, Failed: "session guard"})
	}
	if ss.sv.Suspension == nil {
		closeConnAdmission(ctx, rt, conn, ss.admission)
	} else {
		h.sessions[conn] = ss
	}
}

// HandleDisconnect discards the session state for conn.
func (h *SessionHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.finalizeDisconnect(conn)
}

func (h *SessionHandler) finalizeDisconnect(conn Conn) {
	h.rt.retireAccept(conn)
	sessionCleanup(h.sessions, conn)
}

// HandleClose ignores close completions because session cleanup happens on
// disconnect.
func (h *SessionHandler) HandleClose(ctx context.Context, fd int32) {}

// HandleStop discards all active sessions.
func (h *SessionHandler) HandleStop(ctx context.Context) {
	sessionShutdown(h.sessions)
}

// ConnCtx returns the ambient [ConnContext] for a connection managed by
// this SessionHandler. Returns the zero value and false if the connection
// has no active session. Symmetric with [EffHandler.ConnCtx].
func (h *SessionHandler) ConnCtx(conn Conn) (ConnContext, bool) {
	ss := h.sessions[conn]
	if ss == nil || ss.sv.Suspension == nil {
		return ConnContext{}, false
	}
	return ss.sv.Ctx, true
}
