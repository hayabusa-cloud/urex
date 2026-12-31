// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.
// Handler dispatching and routing inspired by kodama/realtime/controller.go.

package urex

import (
	"context"

	"code.hybscloud.com/cove/expr"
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
	resolvedGuard *handlerGuards
}

// Each guarded prefix contributes one group shared by its descendants.
// SearchGuarded exposes the conjunction. Runtime dispatch also needs the
// boundaries between registrations, even within a single prefix.
type handlerGuards struct {
	parent *handlerGuards
	local  []ConnRule
	all    ConnReqExpr
}

func (g *handlerGuards) extend(local []ConnReqExpr) *handlerGuards {
	if len(local) == 0 {
		return g
	}
	all := expr.All(local...)
	if g != nil {
		all = expr.All(g.all, all)
	}
	rules := make([]ConnRule, len(local))
	for i, check := range local {
		rules[i] = RequireConnExpr("dispatch guard", check)
	}
	return &handlerGuards{parent: g, local: rules, all: all}
}

func (g *handlerGuards) check(ctx context.Context, event *guardedEvent) bool {
	// At most 17 prefix lengths, independent of the number of guards.
	if g.parent != nil && !g.parent.check(ctx, event) {
		return false
	}
	for _, rule := range g.local {
		if !event.check(ctx, rule) {
			return false
		}
	}
	return true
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

// UseGuard registers a guard on the top bits of code. [HandlerTree.Build]
// combines inherited and local guards from root to leaf with [expr.All].
// An unset expression panics. Keep borrowed operands unchanged during use.
//
// [NewGuardedCodeDispatcher] checks the guards only when the connection
// has a [ConnContextMap] entry. Without an entry the matched handler runs
// unchecked. A runtime-bound dispatcher stops between registrations if a
// guard closes the connection.
func (t *HandlerTree) UseGuard(code EventCode, bits uint8, req ConnReqExpr) {
	if req.IsZero() {
		panic("urex: unset dispatch guard")
	}
	node := t.peekOrCreate(code, bits)
	node.guards = append(node.guards, req)
}

// Build pre-composes middleware and handlers at every node in the tree.
// Call this after all Register, Use and UseGuard calls, before binding the
// dispatcher to a Runtime.
// After Build, Search returns the cached handler without allocation.
func (t *HandlerTree) Build() {
	t.build(nil, nil)
}

func (t *HandlerTree) build(inherited Middleware, inheritedGuard *handlerGuards) {
	mw := inherited
	for _, m := range t.middlewares {
		if mw == nil {
			mw = m
		} else {
			mw = mw.Left(m)
		}
	}

	guard := inheritedGuard.extend(t.guards)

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
// [ConnReqExpr] guard. A match without guards returns [expr.True].
// A missing handler returns nil and an unset expression.
// The returned expression checks the supplied context. [CodeDispatcher]
// additionally tracks connection lifetime between registered guards.
func (t *HandlerTree) SearchGuarded(code EventCode) (Handler, ConnReqExpr) {
	best := t.match(code)
	if best == nil {
		return nil, ConnReqExpr{}
	}
	if best.resolvedGuard == nil {
		return best.resolved, expr.True[ConnContext]()
	}
	return best.resolved, best.resolvedGuard.all
}

func (t *HandlerTree) match(code EventCode) *HandlerTree {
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
	return best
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
// [NewGuardedCodeDispatcher] applies tree guards on a context map hit.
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

// NewGuardedCodeDispatcher routes data like [NewCodeDispatcher] and checks
// [HandlerTree.UseGuard] guards when m contains the connection's [ConnContext].
// If m is nil or the entry is missing, the matched handler receives the data
// without a guard check. [WithConnContext] creates entries on accept. For a
// rule that also covers [Runtime.Connect], use [PolicyRule] at [DeliveryFrontier].
//
// A failed guard suppresses delivery. A bound runtime reports [GuardViolation]
// and closes the connection if it is still live. If rt is nil, [NewRuntime]
// binds the dispatcher during setup. Standalone use with nil only suppresses
// delivery.
func NewGuardedCodeDispatcher(tree *HandlerTree, fallback Handler, codeFunc func([]byte) EventCode, m *ConnContextMap, rt *Runtime) *CodeDispatcher {
	return &CodeDispatcher{
		delegatingHandler: delegatingHandler{next: fallback},
		tree:              tree,
		codeFunc:          codeFunc,
		connCtxMap:        m,
		rt:                rt,
	}
}

// Like muxBinding, this node binds the receiver on every path that
// exposes its children, including methods promoted through embedding.
type dispatcherBinding CodeDispatcher

func (d *CodeDispatcher) runtimeChildren() []any {
	return []any{(*dispatcherBinding)(d)}
}

func (d *dispatcherBinding) bindRuntime(rt *Runtime)        { d.rt = rt }
func (d *dispatcherBinding) runtimeOwner() (*Runtime, bool) { return d.rt, true }

// HandleData routes data by event code and uses the fallback only when no
// handler matches. A missing context skips the guards on the matched route.
func (d *CodeDispatcher) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := borrowAdmission(d.rt, conn)
	if !admission.live() {
		return
	}
	code := d.codeFunc(data)
	if !admission.live() {
		return
	}
	node := d.tree.match(code)
	if node == nil {
		d.next.HandleData(ctx, conn, data)
		return
	}
	h := node.resolved
	if d.connCtxMap != nil && node.resolvedGuard != nil {
		if cc := d.connCtxMap.Lookup(conn); cc != nil {
			event := guardedEvent{view: *cc, conn: conn, rt: d.rt, admission: admission}
			if !node.resolvedGuard.check(ctx, &event) {
				return
			}
		}
	}
	h.HandleData(ctx, conn, data)
}

// runtimeChildren exposes the fallback, the optional map binding and the
// handlers reachable through the tree. Registration is off the data path.
func (d *dispatcherBinding) runtimeChildren() []any {
	out := []any{d.next}
	if d.connCtxMap != nil {
		out = append(out, (*connContextBinding)(d.connCtxMap))
	}
	return collectTreeHandlers(d.tree, out)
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
