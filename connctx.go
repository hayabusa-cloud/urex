// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"slices"
	"time"

	"code.hybscloud.com/cove"
)

// ConnContext carries ambient metadata for a connection.
// It is threaded through handler chains via [cove.View].
type ConnContext struct {
	Conn       Conn
	Listener   Listener
	AcceptedAt time.Time
	LastDataAt time.Time
}

// ConnView is a cove.View pairing a [ConnContext] with a focused value.
type ConnView[A any] = cove.View[ConnContext, A]

// ConnSuspensionView is a cove.SuspensionView carrying ConnContext
// through effect suspension boundaries. It is the contextualized
// suspension type used by [EffHandler] and [SessionHandler].
type ConnSuspensionView = cove.SuspensionView[ConnContext, struct{}]

// evolveLastDataAt is the context-evolution function for data progress.
// It advances LastDataAt to the current time, implementing the
// progress-indexed context law: context evolves only on actual progress.
func evolveLastDataAt(cc ConnContext) ConnContext {
	cc.LastDataAt = time.Now()
	return cc
}

// NewConnContext creates a ConnContext for a newly accepted connection.
func NewConnContext(conn Conn, listener Listener) ConnContext {
	now := time.Now()
	return ConnContext{
		Conn:       conn,
		Listener:   listener,
		AcceptedAt: now,
		LastDataAt: now,
	}
}

// Observe creates a ConnView with the given value.
func Observe[A any](cc ConnContext, value A) ConnView[A] {
	return cove.Observe[ConnContext, A](cc, value)
}

// ConnRequirement is a cove.Req for connection context predicates.
type ConnRequirement = cove.Req[ConnContext]

// ConnRule is a named cove.Rule for connection context invariants.
type ConnRule = cove.Rule[ConnContext]

// ConnReqExpr is a cove.ReqExpr for data-driven connection context
// predicates. Unlike [ConnRequirement] (a closure), ConnReqExpr is
// composable via [cove.ExprAll], [cove.ExprAny], [cove.ExprNot] and
// transportable via [cove.ExprPullback]. The zero value is ExprTrue.
type ConnReqExpr = cove.ReqExpr[ConnContext]

// ConnRuleExpr is a named cove.RuleExpr for data-driven connection
// context invariants.
type ConnRuleExpr = cove.RuleExpr[ConnContext]

// RequireConn creates a named rule for connection context.
func RequireConn(name string, check ConnRequirement) ConnRule {
	return cove.Require[ConnContext](name, check)
}

// RequireConnExpr creates a named Expr-world rule for connection context.
func RequireConnExpr(name string, check ConnReqExpr) ConnRuleExpr {
	return cove.RequireExpr[ConnContext](name, check)
}

func reifyConnRequirement(req ConnRequirement) ConnReqExpr {
	return cove.ReifyReq(req)
}

func reifyConnRule(rule ConnRule) ConnRuleExpr {
	return ConnRuleExpr{
		Name:  rule.Name,
		Check: reifyConnRequirement(rule.Check),
	}
}

func reifyConnRules(rules []ConnRule) []ConnRuleExpr {
	if len(rules) == 0 {
		return nil
	}
	exprRules := make([]ConnRuleExpr, len(rules))
	for i := range rules {
		exprRules[i] = reifyConnRule(rules[i])
	}
	return exprRules
}

// IsAlive returns a requirement that checks if a connection is valid.
func IsAlive() ConnRequirement {
	return func(cc ConnContext) bool {
		return cc.Conn >= 0
	}
}

// IsAliveExpr returns an Expr-world requirement that checks if a
// connection is valid. Composable via [cove.ExprAll], [cove.ExprAny].
func IsAliveExpr() ConnReqExpr {
	return cove.ExprAtom(func(cc ConnContext) bool {
		return cc.Conn >= 0
	})
}

// IdleLessThan returns a requirement that checks if a connection's
// idle time is within the specified duration.
func IdleLessThan(maxIdle time.Duration) ConnRequirement {
	return func(cc ConnContext) bool {
		return time.Since(cc.LastDataAt) < maxIdle
	}
}

// IdleLessThanExpr returns an Expr-world requirement that checks if a
// connection's idle time is within the specified duration.
func IdleLessThanExpr(maxIdle time.Duration) ConnReqExpr {
	return cove.ExprAtom(func(cc ConnContext) bool {
		return time.Since(cc.LastDataAt) < maxIdle
	})
}

// ConnContextMap stores connection metadata for one event-loop goroutine.
// Create it with [NewConnContextMap] and install [WithConnContext] before
// readers. Paths in one runtime can share the same map. Binding a wrapper,
// guard or guarded dispatcher binds its map to that runtime for life.
// Only [WithConnContext] registers cleanup. Do not copy the map.
// Construction and connection admission may allocate. [ConnContextMap.Lookup]
// does not allocate or traverse a Go context.
type ConnContextMap struct {
	entries map[Conn]*ConnContext
	owner   *Runtime
}

// The graph keys nodes by type and address. A reader and a publisher
// share the binding. Visiting a reader first must not hide cleanup when
// a publisher joins later. Neither hook is promoted by embedding the map.
type connContextBinding ConnContextMap
type connContextCleanup ConnContextMap

func (m *connContextBinding) bindRuntime(rt *Runtime)        { m.owner = rt }
func (m *connContextBinding) runtimeOwner() (*Runtime, bool) { return m.owner, true }
func (m *connContextCleanup) finalizeDisconnect(conn Conn) {
	delete(m.entries, conn)
}

// NewConnContextMap creates a ConnContextMap.
func NewConnContextMap() *ConnContextMap {
	return &ConnContextMap{entries: make(map[Conn]*ConnContext)}
}

// Lookup returns the stored ConnContext for conn, or nil if no entry exists.
// A runtime keeps the entry available throughout disconnect delivery,
// including later handlers and middleware returning from delegation.
func (m *ConnContextMap) Lookup(conn Conn) *ConnContext {
	return m.entries[conn]
}

// Len returns the number of active connections tracked by this map.
func (m *ConnContextMap) Len() int {
	return len(m.entries)
}

// ConnCountGuardExpr returns a [ConnReqExpr] that checks whether the
// number of active connections (tracked by the given [ConnContextMap])
// is at or below maxConns. The guard captures the map reference and
// evaluates connection count at check time, making it suitable for
// [GuardExprMiddleware], [HandlerTree.UseGuard], or handler guard options.
//
// The ConnContext argument is ignored; the guard depends on aggregate
// state rather than individual connection state.
func ConnCountGuardExpr(m *ConnContextMap, maxConns int) ConnReqExpr {
	return cove.ExprAtom(func(_ ConnContext) bool {
		return m.Len() <= maxConns
	})
}

// AcceptFilterMiddleware creates a [Middleware] that filters accepted
// connections. If accept returns false, the accept event is not forwarded
// to the next handler and the connection is closed via the runtime.
// This enables accept-time gating by listener, address, or connection
// properties before the connection enters the handler pipeline.
//
// If rt is nil and the middleware is used outside [NewRuntime], rejected
// connections are not closed (the accept event is simply suppressed).
// When installed in a handler graph passed to [NewRuntime], a nil runtime
// is bound automatically before serving begins.
func AcceptFilterMiddleware(rt *Runtime, accept func(Conn, Listener) bool) Middleware {
	return func(next Handler) Handler {
		return &acceptFilterHandler{
			delegatingHandler: delegatingHandler{next: next},
			rt:                newRuntimeRef(rt),
			accept:            accept,
		}
	}
}

type acceptFilterHandler struct {
	delegatingHandler
	rt     *runtimeRef
	accept func(Conn, Listener) bool
}

func (h *acceptFilterHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	rt := h.rt.get()
	admission := borrowAdmission(rt, conn)
	accepted := h.accept(conn, listener)
	if !admission.live() {
		return
	}
	if !accepted {
		closeConn(ctx, rt, conn)
		return
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *acceptFilterHandler) bindRuntime(rt *Runtime)        { h.rt.bindRuntime(rt) }
func (h *acceptFilterHandler) runtimeOwner() (*Runtime, bool) { return h.rt.get(), true }

// PullbackConnGuard projects a guard defined over a broader context B
// through a projection function, producing a [ConnReqExpr]. This uses
// [cove.ExprPullback] to transport guard semantics across context
// boundaries without rewriting the guard logic.
//
// Example applying a listener-scoped guard to connection context:
//
//	type ListenerCtx struct{ Listener urex.Listener }
//	listenerGuard := cove.ExprAtom(func(lc ListenerCtx) bool {
//	    return lc.Listener >= 0
//	})
//	connGuard := urex.PullbackConnGuard(listenerGuard, func(cc urex.ConnContext) ListenerCtx {
//	    return ListenerCtx{Listener: cc.Listener}
//	})
func PullbackConnGuard[B any](guard cove.ReqExpr[B], project func(ConnContext) B) ConnReqExpr {
	return cove.ExprPullback(guard, project)
}

// CheckedConn is a [Conn] value paired with a boolean context requirement.
// Use [CheckConn] to construct. Check verifies the requirement holds;
// IntoView yields a [ConnView] when it does.
type CheckedConn = cove.Checked[ConnContext, Conn]

// GuardedConn is a [Conn] value paired with a named context rule.
// Use [GuardConn] to construct. Check returns a [cove.Report]; IntoView
// yields a [ConnView] and report when the rule holds.
type GuardedConn = cove.Guarded[ConnContext, Conn]

// CheckedConnExpr is the Expr-world counterpart of [CheckedConn].
// The requirement is a composable [ConnReqExpr].
type CheckedConnExpr = cove.CheckedExpr[ConnContext, Conn]

// GuardedConnExpr is the Expr-world counterpart of [GuardedConn].
// The rule is a composable [ConnRuleExpr].
type GuardedConnExpr = cove.GuardedExpr[ConnContext, Conn]

// CheckConn creates a [CheckedConn] pairing conn with a boolean requirement.
func CheckConn(req ConnRequirement, conn Conn) CheckedConn {
	return cove.Guard[ConnContext, Conn](req, conn)
}

// GuardConn creates a [GuardedConn] pairing conn with a named rule.
func GuardConn(rule ConnRule, conn Conn) GuardedConn {
	return cove.GuardRule[ConnContext, Conn](rule, conn)
}

// CheckConnExpr creates a [CheckedConnExpr] pairing conn with an
// Expr-world requirement.
func CheckConnExpr(req ConnReqExpr, conn Conn) CheckedConnExpr {
	return cove.GuardExpr[ConnContext, Conn](req, conn)
}

// GuardConnExpr creates a [GuardedConnExpr] pairing conn with an
// Expr-world named rule.
func GuardConnExpr(rule ConnRuleExpr, conn Conn) GuardedConnExpr {
	return cove.GuardRuleExpr[ConnContext, Conn](rule, conn)
}

// connCtxKey is the Go context key for ConnContext storage.
type connCtxKey struct{}

// ConnContextFrom extracts the [ConnContext] from a Go context.
// Returns the zero value and false if not present.
//
// ConnContext is injected into the Go context only during accept events.
// For data, written, and disconnect events use [ConnContextMap.Lookup].
func ConnContextFrom(ctx context.Context) (ConnContext, bool) {
	cc, ok := ctx.Value(connCtxKey{}).(*ConnContext)
	if !ok || cc == nil {
		return ConnContext{}, false
	}
	return *cc, true
}

// WithConnContext creates a [Middleware] that maintains per-connection
// [ConnContext] in the given [ConnContextMap]. On accept, the ConnContext
// is also injected into the Go context. Metadata and Go context construction
// may allocate at admission; data, written, and disconnect handlers can use
// [ConnContextMap.Lookup] without allocating.
//
// Downstream handlers retrieve ConnContext via m.Lookup(conn) for the
// hot path, or via [ConnContextFrom](ctx) for the accept handler.
// In a runtime, the first accept delivered to a wrapper creates the entry.
// Other wrappers sharing m use that same entry for the admission. The runtime
// removes it after the outer disconnect callback returns, even if a wrapper
// suppresses delivery. Standalone use must deliver HandleDisconnect to
// release the entry.
func WithConnContext(m *ConnContextMap) Middleware {
	return func(next Handler) Handler {
		return &connCtxHandler{connMiddleware: newConnMiddleware(next, nil), contexts: (*connContextBinding)(m)}
	}
}

type connCtxHandler struct {
	connMiddleware
	contexts *connContextBinding
}

func (h *connCtxHandler) runtimeChildren() []any {
	return []any{h.next, h.contexts, (*connContextCleanup)(h.contexts)}
}

func (h *connCtxHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	var cc *ConnContext
	if h.registered {
		cc = h.contexts.entries[conn]
	}
	if cc == nil {
		cc = new(NewConnContext(conn, listener))
		h.contexts.entries[conn] = cc
	}
	h.next.HandleAccept(context.WithValue(ctx, connCtxKey{}, cc), conn, listener)
}

func (h *connCtxHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	if cc := h.contexts.entries[conn]; cc != nil {
		cc.LastDataAt = time.Now()
	}
	h.next.HandleData(ctx, conn, data)
}

func (h *connCtxHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	if h.registered {
		h.next.HandleDisconnect(ctx, conn)
		return
	}
	// A standalone callback can install a new entry on the same descriptor.
	cc := h.contexts.entries[conn]
	h.next.HandleDisconnect(ctx, conn)
	if h.contexts.entries[conn] == cc {
		delete(h.contexts.entries, conn)
	}
}

// GuardMiddleware creates a [Middleware] that checks [ConnRule] invariants
// before passing data events to the next handler. If any rule fails, the
// connection is closed via the runtime and the data event is suppressed.
// Rules see one context snapshot. If a rule closes the connection, no
// later rule or downstream data handler runs for that event.
//
// It uses the [ConnContextMap] for zero-allocation lookup in the data hot path.
// Closure-form rules are reified once at middleware construction so the steady
// path reuses the same Expr-world handler as [GuardExprMiddleware]. If the
// connection has no ConnContext, events pass through. If rt is nil during
// setup, [NewRuntime] binds the middleware automatically when the final handler
// graph is installed.
func GuardMiddleware(rt *Runtime, m *ConnContextMap, rules ...ConnRule) Middleware {
	return guardMiddleware(rt, m, reifyConnRules(rules))
}

// GuardExprMiddleware creates a [Middleware] that checks [ConnRuleExpr]
// invariants before passing data events to the next handler. This is
// the Expr-world counterpart of [GuardMiddleware]: rules are data-driven
// and composable via [cove.ExprAll], [cove.ExprAny], [cove.ExprNot],
// and transportable via [cove.PullbackRuleExpr].
// The rule list is copied at construction. Expressions keep their original
// operands and evaluate against one snapshot of the connection context.
// A runtime checks for retirement between registered rules. Each expression
// controls the evaluation of its own operands.
//
// If any rule fails, the connection is closed via the runtime and the
// data event is suppressed. If the connection has no ConnContext, events
// pass through. If rt is nil during setup, [NewRuntime] binds the middleware
// automatically when the final handler graph is installed.
func GuardExprMiddleware(rt *Runtime, m *ConnContextMap, rules ...ConnRuleExpr) Middleware {
	return guardMiddleware(rt, m, slices.Clone(rules))
}

func guardMiddleware(rt *Runtime, m *ConnContextMap, rules []ConnRuleExpr) Middleware {
	return func(next Handler) Handler {
		return &guardExprHandler{
			delegatingHandler: delegatingHandler{next: next},
			rt:                runtimeRef{rt: rt},
			contexts:          (*connContextBinding)(m),
			rules:             rules,
		}
	}
}

type guardExprHandler struct {
	delegatingHandler
	rt       runtimeRef
	contexts *connContextBinding
	rules    []ConnRuleExpr
}

func (h *guardExprHandler) runtimeChildren() []any {
	return []any{h.next, h.contexts}
}

// A guard list reads one metadata snapshot. Its authority to continue can
// change on every return, including a true result from a predicate.
type guardedEvent struct {
	view      ConnContext
	conn      Conn
	rt        *Runtime
	admission callbackAdmission
}

func (e *guardedEvent) check(ctx context.Context, rule ConnRuleExpr) bool {
	report := cove.CheckRuleExpr(e.view, rule)
	if !report.OK() {
		if e.rt != nil {
			e.rt.handler.HandleError(ctx, &GuardViolation{Conn: e.conn, Failed: report.FailedRule()})
			if e.admission.live() {
				closeConn(ctx, e.rt, e.conn)
			}
		}
		return false
	}
	return e.admission.live()
}

func (h *guardExprHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	rt := h.rt.get()
	admission := borrowAdmission(rt, conn)
	if cc := h.contexts.entries[conn]; cc != nil && len(h.rules) != 0 {
		event := guardedEvent{view: *cc, conn: conn, rt: rt, admission: admission}
		for _, rule := range h.rules {
			if !event.check(ctx, rule) {
				return
			}
		}
	} else if !admission.live() {
		return
	}
	h.next.HandleData(ctx, conn, data)
}

func (h *guardExprHandler) bindRuntime(rt *Runtime)        { h.rt.bindRuntime(rt) }
func (h *guardExprHandler) runtimeOwner() (*Runtime, bool) { return h.rt.get(), true }
