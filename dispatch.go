// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.
// Handler dispatching and routing inspired by kodama/realtime/controller.go.

package urex

import (
	"context"

	"code.hybscloud.com/cove"
)

// EventCode is a 16-bit event discriminator used by [HandlerTree] for
// routing. Applications define their own code space; the tree routes by
// exact match with prefix inheritance of middleware.
type EventCode uint16

// HandlerTree is a binary-tree event dispatcher. It routes events by
// [EventCode] (uint16) using bit-level binary tree traversal: each bit of the
// code selects a left (0) or right (1) child at the corresponding depth.
//
// Middleware registered at a tree node is inherited by all descendants;
// handlers at deeper nodes see accumulated middleware from root to leaf.
//
// HandlerTree is designed for the single-goroutine proactor model. Complete
// registration and [HandlerTree.Build] before binding its dispatcher to a
// Runtime. Do not modify or rebuild a bound tree. Search is lock-free.
//
//	tree := new(urex.HandlerTree)
//	tree.Register(0x0001, echoHandler)
//	tree.Use(0x00, 8, loggingMiddleware)  // covers codes 0x00xx
//	tree.Build()                          // pre-compose middleware
//	h := tree.Search(0x0001)              // → loggingMiddleware(echoHandler)
type HandlerTree struct {
	depth         uint8
	children      [2]*HandlerTree
	handlers      []Handler
	middlewares   []Middleware
	guards        []ConnReqExpr
	resolved      Handler
	resolvedGuard ConnReqExpr
}

// Register adds a handler at the node corresponding to the full 16-bit code.
// Multiple handlers at the same code are combined via [CombineHandlers]
// during [HandlerTree.Build].
func (t *HandlerTree) Register(code EventCode, h Handler) {
	node := t.peekOrCreate(code, 16)
	node.handlers = append(node.handlers, h)
}

// Use registers a middleware at the node reached by traversing the top
// bits of code. bits controls the prefix depth (0–16): 0 means root
// (applies to all codes), 8 means the first byte of code, 16 means
// exact code match.
//
// Middleware at a node is inherited by all descendants. During Build,
// middlewares accumulate from root to the target leaf, with each layer
// wrapped via [Middleware.Left] (outermost first).
func (t *HandlerTree) Use(code EventCode, bits uint8, m Middleware) {
	node := t.peekOrCreate(code, bits)
	node.middlewares = append(node.middlewares, m)
}

// UseGuard registers an Expr-world [ConnReqExpr] guard at the node
// reached by traversing the top bits of code. Guards accumulate
// root-to-leaf via [cove.ExprAll] during [HandlerTree.Build]: a handler
// at a leaf node inherits all ancestor guards as a conjunction.
//
// At dispatch time, the accumulated guard is checked against the
// connection's [ConnContext] before the handler is invoked. If the
// guard fails, the event is suppressed (see [CodeDispatcher]).
func (t *HandlerTree) UseGuard(code EventCode, bits uint8, req ConnReqExpr) {
	node := t.peekOrCreate(code, bits)
	node.guards = append(node.guards, req)
}

// Build pre-composes middleware and handlers at every node in the tree.
// Call this after all Register, Use and UseGuard calls, before binding the
// dispatcher to a Runtime.
// After Build, Search returns the cached handler without allocation.
func (t *HandlerTree) Build() {
	t.build(nil, ConnReqExpr{})
}

func (t *HandlerTree) build(inherited Middleware, inheritedGuard ConnReqExpr) {
	mw := inherited
	for _, m := range t.middlewares {
		if mw == nil {
			mw = m
		} else {
			mw = mw.Left(m)
		}
	}

	guard := inheritedGuard
	for _, g := range t.guards {
		guard = cove.ExprAll(guard, g)
	}

	if len(t.handlers) > 0 {
		h := CombineHandlers(t.handlers...)
		if mw != nil {
			h = mw(h)
		}
		t.resolved = h
		t.resolvedGuard = guard
	}

	for i := range t.children {
		if t.children[i] != nil {
			t.children[i].build(mw, guard)
		}
	}
}

// Search traverses the tree following the bits of code and returns the
// deepest pre-resolved handler. Call [HandlerTree.Build] before Search.
//
// Returns nil if no handler is registered at the code or any prefix.
// The search is O(16), constant time, and zero allocations.
func (t *HandlerTree) Search(code EventCode) Handler {
	node := t
	var best Handler
	for node != nil {
		if node.resolved != nil {
			best = node.resolved
		}
		if node.depth >= 16 {
			break
		}
		child := (code >> (15 - node.depth)) & 1
		node = node.children[child]
	}
	return best
}

// SearchGuarded traverses the tree like [HandlerTree.Search] and returns
// the deepest pre-resolved handler together with its accumulated
// [ConnReqExpr] guard. The zero-value guard (ExprTrue) means no guard
// is registered; [cove.NeedExpr] on a zero guard always returns true.
func (t *HandlerTree) SearchGuarded(code EventCode) (Handler, ConnReqExpr) {
	node := t
	var best *HandlerTree
	for node != nil {
		if node.resolved != nil {
			best = node
		}
		if node.depth >= 16 {
			break
		}
		child := (code >> (15 - node.depth)) & 1
		node = node.children[child]
	}
	if best == nil {
		return nil, ConnReqExpr{}
	}
	return best.resolved, best.resolvedGuard
}

// peekOrCreate navigates to the node at the given prefix depth, creating
// intermediate nodes as needed. bits must be in [0, 16].
func (t *HandlerTree) peekOrCreate(code EventCode, bits uint8) *HandlerTree {
	if bits > 16 {
		bits = 16
	}
	node := t
	for node.depth < bits {
		child := (code >> (15 - node.depth)) & 1
		if node.children[child] == nil {
			node.children[child] = &HandlerTree{depth: node.depth + 1}
		}
		node = node.children[child]
	}
	return node
}

// CodeDispatcher is a [Handler] that routes data events by event code.
// Non-data events (accept, disconnect, error, etc.) are forwarded to a
// fallback handler. The event code is extracted from each data payload
// by a user-supplied function.
//
// When a [ConnContextMap] is set via [NewGuardedCodeDispatcher], the
// dispatcher checks accumulated [ConnReqExpr] guards (registered via
// [HandlerTree.UseGuard]) against the connection's [ConnContext] before
// dispatching. If the guard fails, the data event is suppressed and the
// connection is closed via the runtime.
//
// This bridges the HandlerTree routing with the urex Handler interface,
// providing code-based dispatch within the proactor loop.
// Reachable [ConnFinalizer] instances retire their state independently of
// event routing. Routed handlers that require accept, written, or tick events
// must receive those events through a separate application-defined route.
type CodeDispatcher struct {
	delegatingHandler
	tree       *HandlerTree
	codeFunc   func(data []byte) EventCode
	connCtxMap *ConnContextMap
	rt         *Runtime
}

// NewCodeDispatcher creates a dispatcher that extracts an event code from
// incoming data via codeFunc and routes to the handler found in tree.
// fallback receives all non-data events and data events with no matching
// handler.
func NewCodeDispatcher(tree *HandlerTree, fallback Handler, codeFunc func([]byte) EventCode) *CodeDispatcher {
	return &CodeDispatcher{
		delegatingHandler: delegatingHandler{next: fallback},
		tree:              tree,
		codeFunc:          codeFunc,
	}
}

// NewGuardedCodeDispatcher creates a dispatcher that checks accumulated
// [HandlerTree.UseGuard] guards against the connection's [ConnContext]
// before dispatching data events. If the guard fails, the data event is
// suppressed and the connection is closed via rt. If rt is nil during setup,
// [NewRuntime] binds the dispatcher automatically when the final handler graph
// is installed; standalone use with nil suppresses the event without closing.
func NewGuardedCodeDispatcher(tree *HandlerTree, fallback Handler, codeFunc func([]byte) EventCode, m *ConnContextMap, rt *Runtime) *CodeDispatcher {
	return &CodeDispatcher{
		delegatingHandler: delegatingHandler{next: fallback},
		tree:              tree,
		codeFunc:          codeFunc,
		connCtxMap:        m,
		rt:                rt,
	}
}

func (d *CodeDispatcher) bindRuntime(rt *Runtime) { d.rt = rt }
func (d *CodeDispatcher) boundRuntime() *Runtime  { return d.rt }

// HandleData routes data by event code, checks guards, and falls back
// when no handler matches. If a [ConnContextMap] is configured and the
// handler's accumulated guard fails, the event is suppressed and the
// connection is closed.
func (d *CodeDispatcher) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := connAdmission(d.rt, conn)
	code := d.codeFunc(data)
	if !connDispatchContinues(d.rt, conn, admission) {
		return
	}
	h, guard := d.tree.SearchGuarded(code)
	if h == nil {
		d.next.HandleData(ctx, conn, data)
		return
	}
	if d.connCtxMap != nil {
		if cc := d.connCtxMap.Lookup(conn); cc != nil {
			if !cove.NeedExpr(*cc, guard) {
				if d.rt != nil {
					d.rt.handler.HandleError(ctx, &GuardViolation{
						Conn:   conn,
						Failed: "dispatch guard",
					})
					closeConnAdmission(ctx, d.rt, conn, admission)
				}
				return
			}
		}
	}
	if connDispatchContinues(d.rt, conn, admission) {
		h.HandleData(ctx, conn, data)
	}
}

// runtimeChildren exposes the fallback handler plus every handler reachable
// from the underlying [HandlerTree] for uniform graph binding. The returned
// slice is freshly allocated per call; binding runs once at startup so this
// cost is bounded.
func (d *CodeDispatcher) runtimeChildren() []any {
	out := []any{d.next}
	out = collectTreeHandlers(d.tree, out)
	return out
}

// collectTreeHandlers appends every handler reachable through the tree
// (per-node registered handlers plus the resolved post-Build handler) to
// out, recursing into both children. Order is depth-first; duplicates are
// fine because the binder uses its own `seen` set.
func collectTreeHandlers(t *HandlerTree, out []any) []any {
	if t == nil {
		return out
	}
	for _, h := range t.handlers {
		out = append(out, h)
	}
	if t.resolved != nil {
		out = append(out, t.resolved)
	}
	for _, child := range t.children {
		out = collectTreeHandlers(child, out)
	}
	return out
}
