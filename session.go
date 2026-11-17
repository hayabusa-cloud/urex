// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"errors"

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
//
// Users write the protocol in the Cont-world ([kont.Eff]) for ergonomic
// composition. The runtime converts it to the Expr-world via [kont.Reify]
// and steps it with [kont.StepExpr], achieving defunctionalized stepping
// without per-step closure allocation.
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
func SessionMiddleware(protocol func(conn Conn, peer *sess.Endpoint) kont.Eff[struct{}], opts ...SessionMwOption) Middleware {
	return func(next Handler) Handler {
		h := &sessionHandler{
			delegatingHandler: delegatingHandler{next: next},
			rt:                newRuntimeRef(nil),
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
	peer      *sess.Endpoint
	sv        ConnSuspensionView
	admission *connSendState
}

// sessionAdvance resumes a suspended session protocol computation.
// When progress is true, the ambient context evolves via [evolveLastDataAt].
// Returns the next suspension view (zero when ended) and whether the guard held
// before every attempted operation.
func sessionAdvance(ss *sessionState, progress bool, rt *Runtime, guard ConnReqExpr) (ConnSuspensionView, bool) {
	if ss == nil || ss.sv.Suspension == nil {
		return ConnSuspensionView{}, true
	}
	ctx := ss.sv.Ctx
	if progress {
		ctx = evolveLastDataAt(ctx)
	}
	for {
		if !cove.NeedExpr(ss.sv.Ctx, guard) {
			ss.sv.Discard()
			return ConnSuspensionView{}, false
		}
		if !connDispatchContinues(rt, ctx.Conn, ss.admission) {
			ss.sv.Discard()
			return ConnSuspensionView{}, true
		}
		_, nextSusp, err := sess.Advance[struct{}](ss.driver, ss.sv.Suspension)
		if err != nil && !errors.Is(err, ErrWouldBlock) {
			ss.sv.Discard()
			return ConnSuspensionView{}, true
		}
		if errors.Is(err, ErrWouldBlock) {
			// Unconsumed: suspension and context preserved.
			return ss.sv, true
		}
		if nextSusp == nil {
			return ConnSuspensionView{}, true
		}
		ss.sv = cove.ObserveSuspension[ConnContext, struct{}](ctx, nextSusp)
	}
}

// sessionCleanup discards the session for a disconnected connection.
func sessionCleanup(sessions map[Conn]*sessionState, conn Conn) {
	ss := sessions[conn]
	if ss != nil {
		if ss.sv.Suspension != nil {
			ss.sv.Discard()
		}
		delete(sessions, conn)
	}
}

// sessionShutdown discards all active sessions during shutdown.
func sessionShutdown(sessions map[Conn]*sessionState) {
	for conn, ss := range sessions {
		if ss != nil {
			if ss.sv.Suspension != nil {
				ss.sv.Discard()
			}
			ss.sv = ConnSuspensionView{}
			ss.driver = nil
			ss.peer = nil
		}
		delete(sessions, conn)
	}
}

type sessionHandler struct {
	delegatingHandler
	rt       *runtimeRef
	protocol func(Conn, *sess.Endpoint) kont.Eff[struct{}]
	sessions map[Conn]*sessionState
	guard    ConnReqExpr
}

func (h *sessionHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	rt := h.rt.get()
	admission := connAdmission(rt, conn)
	driver, peer := sess.New()
	expr := kont.Reify(h.protocol(conn, peer))
	connCtx := NewConnContext(conn, listener)
	_, susp := kont.StepExpr[struct{}](expr)

	if susp != nil {
		sv, ok := cove.CheckSuspensionExpr(connCtx, susp, h.guard)
		if !ok || !connDispatchContinues(rt, conn, admission) {
			susp.Discard()
		} else {
			h.sessions[conn] = &sessionState{
				driver:    driver,
				peer:      peer,
				sv:        sv,
				admission: admission,
			}
		}
	}
	if connDispatchContinues(rt, conn, admission) {
		h.next.HandleAccept(ctx, conn, listener)
	}
}

func (h *sessionHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := connAdmission(h.rt.get(), conn)
	h.advanceSession(conn, true)
	if connDispatchContinues(h.rt.get(), conn, admission) {
		h.next.HandleData(ctx, conn, data)
	}
}

func (h *sessionHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	admission := connAdmission(h.rt.get(), conn)
	h.advanceSession(conn, false)
	if connDispatchContinues(h.rt.get(), conn, admission) {
		h.next.HandleWritten(ctx, conn, n)
	}
}

func (h *sessionHandler) advanceSession(conn Conn, progress bool) {
	ss := h.sessions[conn]
	if ss == nil {
		return
	}
	delete(h.sessions, conn)
	ss.sv, _ = sessionAdvance(ss, progress, h.rt.get(), h.guard)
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
	rt       *runtimeRef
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
		rt:       newRuntimeRef(rt),
		protocol: protocol,
		sessions: make(map[Conn]*sessionState),
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

func (h *SessionHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *SessionHandler) boundRuntime() *Runtime  { return h.rt.get() }

func (h *SessionHandler) runtime() *Runtime { return h.rt.get() }

// HandleAccept starts the session protocol for conn, checking the guard before
// each session operation.
func (h *SessionHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	rt := h.runtime()
	admission := connAdmission(rt, conn)
	driver, peer := sess.New()
	expr := kont.Reify(h.protocol(conn, peer, rt))
	connCtx := NewConnContext(conn, listener)
	_, susp := kont.StepExpr[struct{}](expr)

	if susp == nil {
		closeConnAdmission(ctx, rt, conn, admission)
		return
	}
	ss := sessionState{
		driver:    driver,
		peer:      peer,
		sv:        cove.ObserveSuspension[ConnContext, struct{}](connCtx, susp),
		admission: admission,
	}
	var guardOK bool
	ss.sv, guardOK = sessionAdvance(&ss, false, rt, h.guard)
	if !guardOK && rt != nil {
		rt.handler.HandleError(ctx, &GuardViolation{Conn: conn, Failed: "session accept guard"})
	}
	if ss.sv.Suspension == nil {
		closeConnAdmission(ctx, rt, conn, admission)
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
	var guardOK bool
	ss.sv, guardOK = sessionAdvance(ss, progress, rt, h.guard)
	if !guardOK && rt != nil {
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
