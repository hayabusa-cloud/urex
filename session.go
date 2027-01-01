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
	"code.hybscloud.com/sess"
)

// SessionWaker lets the event loop owner run a parked role between socket
// callbacks. Call it after peer progress or an update to the history used
// by [AwaitObservation] or [AwaitTransition]. Both [SessionHandler] and the
// handler returned by [SessionMiddleware] implement it.
//
// Pass the exact peer pointer supplied to the protocol factory for conn.
// A wake targets that peer's current operation. A repeated call may reach
// a later operation. WakeSession returns true if it gave the session a turn,
// even if it blocked again or finished. It returns false for a missing or
// already running session, a different peer, a stopped policy endpoint
// or a stopping runtime.
//
// Waking checks the session guard directly. It leaves the data timestamp
// unchanged and bypasses surrounding socket middleware. Serialize calls
// with callbacks and configure required authorization on the session.
// A shutdown requested during an outermost wake runs after that turn.
type SessionWaker interface {
	WakeSession(ctx context.Context, conn Conn, peer *sess.Endpoint) bool
}

// SessionMiddleware starts a local [sess] role for each accepted connection
// and forwards events to the next handler. The protocol factory receives
// the connection and the peer endpoint. The application maps session values
// to socket bytes. Use [EffMiddleware] when the role needs socket I/O.
//
// On accept, [kont.Reify] and [step.StartExpr] run the role to its first operation
// or return. The middleware checks the guard and parks a permitted operation.
// To run it immediately after accept, call [SessionWaker.WakeSession] with
// the original peer. [SessionHandler] tries the first operation during accept.
//
// A wake, data event or write completion advances the role until it blocks
// or finishes. [WithSessionMwGuard] checks each attempt. Rejection discards
// the role. The middleware forwards data and write events afterward if the
// original connection is still live.
//
// Several paths to one instance in a runtime graph start the protocol once,
// even if it returns immediately or the guard rejects it. Each live visit
// still forwards the accept. If this connection retires or HandleStop runs
// during the factory, the middleware skips the computation and the downstream
// accept. Calling [Runtime.Stop] during dispatch defers teardown. If a callback
// retires the role, the middleware drops its next wait and the triggering event.
//
// When installed in a Runtime, remaining session state is discarded after the
// root Disconnect callback returns, even if a wrapper suppressed delivery.
// Standalone use must deliver each accept once and call HandleDisconnect
// or HandleStop for cleanup.
// The option list is copied now and applied to each fresh handler.
func SessionMiddleware(protocol func(conn Conn, peer *sess.Endpoint) kont.Eff[struct{}], opts ...SessionMwOption) Middleware {
	opts = slices.Clone(opts)
	return func(next Handler) Handler {
		h := &sessionHandler{
			guard:             cove.True[ConnContext](),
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
// Omit the option for unrestricted access. A nil requirement panics.
func WithSessionMwGuard(req ConnRequirement) SessionMwOption {
	requireConnCheck(req)
	return func(h *sessionHandler) { h.guard = req }
}

// WithSessionMwGuardExpr applies [WithSessionMwGuard] to an expression.
// It panics if req is unset.
// Keep borrowed operands unchanged while the handler is in use.
func WithSessionMwGuardExpr(req ConnReqExpr) SessionMwOption {
	return WithSessionMwGuard(req.Predicate())
}

type sessionState struct {
	driver    *sess.Endpoint
	peer      *sess.Endpoint
	sv        ConnSuspensionView
	admission *connSendState
}

type sessionDispatch = protocolTurn[sessionState]

func (ss *sessionState) protocolAdmission() *connSendState { return ss.admission }

func (ss *sessionState) start(turn sessionDispatch, listener Listener, protocol kont.Eff[struct{}]) {
	// The factory has returned. It may have closed conn before Reify
	// can run the first part of the protocol.
	if !turn.live() {
		return
	}
	expr := kont.Reify(protocol)
	ctx := NewConnContext(turn.conn, listener)
	_, first := step.StartExpr(ctx, expr)
	ss.observe(turn, first)
}

// Initial stepping and a successful resume can both run application code.
// Only expose a fresh suspension to its guard on the original admission.
func (ss *sessionState) observe(turn sessionDispatch, next ConnSuspensionView) {
	ss.sv = next
	if !next.Completed() && !turn.live() {
		ss.discard()
	}
}

func (ss *sessionState) discard() {
	if !ss.sv.Completed() {
		ss.sv.Discard()
		ss.sv = ConnSuspensionView{}
	}
}

// advance returns false only on guard rejection. The caller owns the
// detached session until the protocol ends or an operation blocks.
func (ss *sessionState) advance(progress bool, turn sessionDispatch, guard ConnRequirement) bool {
	ctx := ss.sv.Ask()
	if progress {
		ctx = evolveLastDataAt(ctx)
	}
	for !ss.sv.Completed() {
		ok := ss.sv.PendingIf(guard)
		if !ok || !turn.live() {
			ss.discard()
			return ok
		}
		next, err := ss.attempt(turn)
		if err != nil {
			// A blocked attempt keeps both the suspension and its original context.
			if !iox.IsWouldBlock(err) {
				ss.discard()
			}
			return err != errReadRejected
		}
		ss.observe(turn, next.WithContext(ctx))
	}
	return true
}

// sessionCleanup discards the session for a disconnected connection.
func sessionCleanup(sessions map[Conn]*sessionState, conn Conn) {
	ss := sessions[conn]
	delete(sessions, conn)
	if ss != nil {
		ss.discard()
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
	guard    ConnRequirement
}

func (h *sessionHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	turn, action := h.rt.begin(conn, h.sessions)
	switch action {
	case ignoreAccept:
		return
	case repeatAccept:
		h.next.HandleAccept(ctx, conn, listener)
		return
	}
	driver, peer := sess.New()
	ss := sessionState{driver: driver, peer: peer, admission: turn.admission}
	ss.start(turn, listener, h.protocol(conn, peer))
	if !ss.sv.Completed() && !ss.sv.PendingIf(h.guard) {
		ss.discard()
	}
	if !turn.leave() || !connDispatchContinues(turn.rt, conn, turn.admission) {
		ss.discard()
		return
	}
	if !ss.sv.Completed() {
		h.sessions[conn] = new(ss)
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *sessionHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := borrowAdmission(h.rt.get(), conn)
	if h.advanceSession(conn, true) && admission.live() {
		h.next.HandleData(ctx, conn, data)
	}
}

func (h *sessionHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	admission := borrowAdmission(h.rt.get(), conn)
	if h.advanceSession(conn, false) && admission.live() {
		h.next.HandleWritten(ctx, conn, n)
	}
}

func (h *sessionHandler) WakeSession(_ context.Context, conn Conn, peer *sess.Endpoint) bool {
	return h.sessions[conn].wake(h.rt.get(), conn, peer, func() { h.advanceSession(conn, false) })
}

func (ss *sessionState) wake(rt *Runtime, conn Conn, peer *sess.Endpoint, advance func()) bool {
	if ss == nil || ss.peer != peer {
		return false
	}
	if rt != nil {
		if rt.isStopping() || !connDispatchContinues(rt, conn, ss.admission) {
			return false
		}
		// Between polls the wake owns the outer dispatch. Defer shutdown
		// until the role has finished or returned its live suspension.
		if !rt.dispatchActive {
			rt.dispatchActive = true
			defer rt.finishDispatch(nil)
		}
	}
	advance()
	return true
}

func (h *sessionHandler) advanceSession(conn Conn, progress bool) bool {
	ss := h.sessions[conn]
	if ss == nil || !protocolInputLive(ss.admission) {
		return true
	}
	turn := enterProtocol(h.rt.get(), conn, h.sessions, ss.admission)
	ss.advance(progress, turn, h.guard)
	if !turn.leave() {
		ss.discard()
		return false
	}
	if !ss.sv.Completed() {
		h.sessions[conn] = ss
	}
	return true
}

func (h *sessionHandler) bindRuntime(rt *Runtime)        { h.rt.bind(rt, h.sessions) }
func (h *sessionHandler) runtimeOwner() (*Runtime, bool) { return h.rt.get(), true }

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

// SessionHandler runs a local session protocol for each accepted connection.
// Use [NewSessionHandler] to supply the protocol before registration.
// It handles events directly. Use [SessionMiddleware] to forward them.
//
// On accept, the handler creates two endpoints with [sess.New]. It passes
// the connection, the peer [sess.Endpoint] and the bound [Runtime], if any,
// to the protocol factory. It runs the role immediately until it finishes
// or blocks. The role can exchange messages with the peer via [sess.Advance]
// and use [AwaitObservation] or [AwaitTransition] for local state.
//
// After a peer send or history update, call [SessionHandler.WakeSession] on
// the event loop owner or wait for [SessionHandler.HandleData] or
// [SessionHandler.HandleWritten]. Session values travel between the two
// local endpoints. Use [EffHandler] for socket reads and writes.
//
// The handler uses [kont.Reify] and [step.StartExpr] to reach the first operation
// or return. Building subsequent protocol steps can allocate closures.
//
// Normal protocol completion closes the original connection if it is still
// live. It never closes a replacement that reuses the same descriptor.
// Runtime discards any remaining suspended session state after its root
// Disconnect callback returns, even if a wrapper suppressed delivery.
// Standalone use must deliver HandleDisconnect or HandleStop for cleanup.
//
// [WithSessionGuard] checks each attempt. The event loop goroutine owns
// the handler and its suspended continuations. Serialize all calls there.
type SessionHandler struct {
	NoopHandler
	rt       *protocolRuntime
	protocol func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}]
	sessions map[Conn]*sessionState
	guard    ConnRequirement
}

// SessionOption configures a [SessionHandler].
type SessionOption func(*SessionHandler)

// WithSessionGuard sets a [ConnRequirement] that must hold before any
// session resumption. If the guard fails, the continuation is discarded
// and the connection closed. Symmetric with [WithEffGuard].
// Omit the option for unrestricted access. A nil requirement panics.
func WithSessionGuard(req ConnRequirement) SessionOption {
	requireConnCheck(req)
	return func(h *SessionHandler) { h.guard = req }
}

// WithSessionGuardExpr applies [WithSessionGuard] to an expression.
// It panics if req is unset.
// Keep borrowed operands unchanged while the handler is in use.
func WithSessionGuardExpr(req ConnReqExpr) SessionOption {
	return WithSessionGuard(req.Predicate())
}

// NewSessionHandler creates a handler that runs the given session-typed
// protocol for each accepted connection. If rt is nil during setup,
// [NewRuntime] binds the handler automatically when the final handler graph
// is installed.
func NewSessionHandler(rt *Runtime, protocol func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}], opts ...SessionOption) *SessionHandler {
	h := &SessionHandler{
		guard:    cove.True[ConnContext](),
		rt:       &protocolRuntime{rt: rt},
		protocol: protocol,
		sessions: make(map[Conn]*sessionState),
	}
	applyOptions(opts, func(opt SessionOption) { opt(h) })
	return h
}

func (h *SessionHandler) bindRuntime(rt *Runtime) { h.rt.bind(rt, h.sessions) }
func (h *SessionHandler) runtimeOwner() (*Runtime, bool) {
	if h == nil || h.rt == nil {
		return nil, false
	}
	return h.rt.get(), true
}

func (h *SessionHandler) runtime() *Runtime { return h.rt.get() }

// HandleAccept starts the session protocol for conn, checking the guard before
// each session operation. Several paths to this handler in a runtime graph
// share one start. Standalone callers should deliver each accept once. A
// repeated call preserves a running or parked session. If conn disconnects
// or HandleStop runs during the factory, the handler skips the returned
// computation. Calling [Runtime.Stop] during dispatch defers teardown.
func (h *SessionHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	turn, action := h.rt.begin(conn, h.sessions)
	if action != startProtocol {
		return
	}
	driver, peer := sess.New()
	ss := sessionState{driver: driver, peer: peer, admission: turn.admission}
	ss.start(turn, listener, h.protocol(conn, peer, turn.rt))
	if h.run(ctx, turn, &ss, false, "session accept guard") {
		h.sessions[conn] = new(ss)
	}
}

// HandleData resumes the session protocol after data progress on conn.
func (h *SessionHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	h.advanceSession(ctx, conn, true)
}

// HandleWritten resumes the session protocol after write completion on conn.
func (h *SessionHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	h.advanceSession(ctx, conn, false)
}

// WakeSession retries the role for the original peer on the event loop owner.
// See [SessionWaker] for the identity and progress contract.
func (h *SessionHandler) WakeSession(ctx context.Context, conn Conn, peer *sess.Endpoint) bool {
	return h.sessions[conn].wake(h.runtime(), conn, peer, func() { h.advanceSession(ctx, conn, false) })
}

func (h *SessionHandler) advanceSession(ctx context.Context, conn Conn, progress bool) {
	ss := h.sessions[conn]
	if ss == nil || !protocolInputLive(ss.admission) {
		return
	}
	turn := enterProtocol(h.runtime(), conn, h.sessions, ss.admission)
	if h.run(ctx, turn, ss, progress, "session guard") {
		h.sessions[conn] = ss
	}
}

// run returns true only when this turn still owns a pending operation.
func (h *SessionHandler) run(ctx context.Context, turn sessionDispatch, ss *sessionState, progress bool, failed string) bool {
	if !ss.advance(progress, turn, h.guard) && turn.rt != nil {
		turn.rt.handler.HandleError(ctx, &GuardViolation{Conn: turn.conn, Failed: failed})
	}
	if !turn.leave() {
		ss.discard()
		return false
	}
	if ss.sv.Completed() {
		closeConnAdmission(ctx, turn.rt, turn.conn, turn.admission)
		return false
	}
	return true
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
	if ss == nil || ss.sv.Completed() {
		return ConnContext{}, false
	}
	return ss.sv.Ask(), true
}
