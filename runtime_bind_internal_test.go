// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
)

type nilFuncHandler func(context.Context)

func (h nilFuncHandler) HandleAccept(ctx context.Context, _ Conn, _ Listener) { h(ctx) }
func (h nilFuncHandler) HandleConnect(ctx context.Context, _ Conn)            { h(ctx) }
func (h nilFuncHandler) HandleData(ctx context.Context, _ Conn, _ []byte)     { h(ctx) }
func (h nilFuncHandler) HandleWritten(ctx context.Context, _ Conn, _ int)     { h(ctx) }
func (h nilFuncHandler) HandleDisconnect(ctx context.Context, _ Conn)         { h(ctx) }
func (h nilFuncHandler) HandleClose(ctx context.Context, _ int32)             { h(ctx) }
func (h nilFuncHandler) HandleListen(ctx context.Context, _ Listener)         { h(ctx) }
func (h nilFuncHandler) HandleTicked(ctx context.Context, _ int, _ time.Time) bool {
	h(ctx)
	return true
}
func (h nilFuncHandler) HandleError(ctx context.Context, _ error) { h(ctx) }
func (h nilFuncHandler) HandleStop(ctx context.Context)           { h(ctx) }

func newBindingRuntime(t *testing.T, h Handler) *Runtime {
	t.Helper()

	rt, err := NewRuntime(h, DefaultRuntimeOptions())
	if err == nil {
		t.Cleanup(rt.Stop)
		return rt
	}

	rt = &Runtime{handler: h}
	bindRuntimeGraph(h, rt)
	return rt
}

func TestBindRuntimeGraphNilInputs(t *testing.T) {
	bindRuntimeGraph(nil, &Runtime{})
	bindRuntimeGraph(NoopHandler{}, nil)
}

func TestValidateRuntimeGraphRejectsNestedNilHandler(t *testing.T) {
	h := CombineHandlers(NoopHandler{}, nil)
	if err := validateRuntimeGraph(h); !errors.Is(err, ErrInvalidHandlerGraph) {
		t.Fatalf("validateRuntimeGraph err = %v, want %v", err, ErrInvalidHandlerGraph)
	}
}

func TestValidateRuntimeGraphRejectsTypedNilFuncHandler(t *testing.T) {
	var h nilFuncHandler
	if err := validateRuntimeGraph(h); !errors.Is(err, ErrInvalidHandlerGraph) {
		t.Fatalf("validateRuntimeGraph err = %v, want %v", err, ErrInvalidHandlerGraph)
	}
}

func TestNewRuntimeBindsRuntimeAwareHandlers(t *testing.T) {
	echo := NewEchoHandler(nil)
	forward := NewForwardHandler(nil, func(Conn) Conn { return 0 })
	eff := NewEffHandler(nil, func(Conn, *Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})
	session := NewSessionHandler(nil, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})

	rt := newBindingRuntime(t, CombineHandlers(echo, forward, eff, session))

	if got := echo.rt.get(); got != rt {
		t.Fatalf("echo runtime = %p, want %p", got, rt)
	}
	if got := forward.rt.get(); got != rt {
		t.Fatalf("forward runtime = %p, want %p", got, rt)
	}
	if got := eff.rt.get(); got != rt {
		t.Fatalf("eff runtime = %p, want %p", got, rt)
	}
	if got := session.rt.get(); got != rt {
		t.Fatalf("session runtime = %p, want %p", got, rt)
	}
}

func TestNewRuntimeBindsRuntimeAwareMiddlewareChain(t *testing.T) {
	ctxMap := NewConnContextMap()
	handler := Chain(
		MaxConnectionsMiddleware(1, nil),
		IdleTimeoutMiddleware(time.Second, nil),
		GuardMiddleware(nil, ctxMap, RequireConn("alive", IsAlive())),
		GuardExprMiddleware(nil, ctxMap, RequireConnExpr("alive", IsAliveExpr())),
	)(NoopHandler{})

	rt := newBindingRuntime(t, handler)

	maxConn, ok := handler.(*maxConnHandler)
	if !ok {
		t.Fatalf("handler = %T, want *maxConnHandler", handler)
	}
	idle, ok := maxConn.next.(*idleTimeoutHandler)
	if !ok {
		t.Fatalf("maxConn.next = %T, want *idleTimeoutHandler", maxConn.next)
	}
	guard, ok := idle.next.(*guardExprHandler)
	if !ok {
		t.Fatalf("idle.next = %T, want *guardExprHandler", idle.next)
	}
	guardExpr, ok := guard.next.(*guardExprHandler)
	if !ok {
		t.Fatalf("guard.next = %T, want *guardExprHandler", guard.next)
	}

	if got := maxConn.rt.get(); got != rt {
		t.Fatalf("maxconn runtime = %p, want %p", got, rt)
	}
	if got := idle.rt.get(); got != rt {
		t.Fatalf("idle runtime = %p, want %p", got, rt)
	}
	if got := guard.rt.get(); got != rt {
		t.Fatalf("guard runtime = %p, want %p", got, rt)
	}
	if got := guardExpr.rt.get(); got != rt {
		t.Fatalf("guardExpr runtime = %p, want %p", got, rt)
	}
}

func TestNewRuntimeBindsEffMiddlewareGraph(t *testing.T) {
	downstream := NewEchoHandler(nil)
	handler := EffMiddleware(nil, func(Conn, *Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})(downstream)

	rt := newBindingRuntime(t, handler)

	eff, ok := handler.(*effMiddlewareHandler)
	if !ok {
		t.Fatalf("handler = %T, want *effMiddlewareHandler", handler)
	}
	if got := eff.eff.rt.get(); got != rt {
		t.Fatalf("embedded eff runtime = %p, want %p", got, rt)
	}
	if got := downstream.rt.get(); got != rt {
		t.Fatalf("downstream runtime = %p, want %p", got, rt)
	}
}

func TestBindRuntimeGraphBindsAcceptFilterMiddleware(t *testing.T) {
	handler := AcceptFilterMiddleware(nil, func(Conn, Listener) bool {
		return true
	})(NoopHandler{})

	acceptFilter, ok := handler.(*acceptFilterHandler)
	if !ok {
		t.Fatalf("handler = %T, want *acceptFilterHandler", handler)
	}
	if got := acceptFilter.rt.get(); got != nil {
		t.Fatalf("accept filter runtime before bind = %p, want nil", got)
	}

	rt := &Runtime{}
	bindRuntimeGraph(handler, rt)
	if got := acceptFilter.rt.get(); got != rt {
		t.Fatalf("accept filter runtime = %p, want %p", got, rt)
	}
}

func TestServeMuxBindsHandlersRegisteredAfterRuntime(t *testing.T) {
	mux := &ServeMux{}
	rt := newBindingRuntime(t, mux)

	echo := NewEchoHandler(nil)
	mux.Handle(echo)
	if got := echo.rt.get(); got != rt {
		t.Fatalf("echo runtime = %p, want %p", got, rt)
	}
}

func TestServeMuxRejectsInvalidHandlerGraphAfterRuntimeBinding(t *testing.T) {
	mux := &ServeMux{rt: &Runtime{}}
	var recovered any
	func() {
		defer func() {
			recovered = recover()
		}()
		mux.HandleAny(lateRecursiveValueContainer{})
	}()

	err, ok := recovered.(error)
	if !ok || !errors.Is(err, ErrInvalidHandlerGraph) {
		t.Fatalf("panic = %v, want ErrInvalidHandlerGraph", recovered)
	}
	if len(mux.registered) != 0 {
		t.Fatal("invalid handler should not be registered")
	}
}

func TestNewRuntimeBindsHandlerTreeResolvedHandlers(t *testing.T) {
	tree := new(HandlerTree)
	tree.Register(0x0042, NoopHandler{})
	tree.Use(0, 0, MaxConnectionsMiddleware(1, nil))
	tree.Build()

	resolved := tree.Search(0x0042)
	maxConn, ok := resolved.(*maxConnHandler)
	if !ok {
		t.Fatalf("resolved handler = %T, want *maxConnHandler", resolved)
	}

	dispatcher := NewCodeDispatcher(tree, NoopHandler{}, func([]byte) EventCode { return 0x0042 })
	rt := newBindingRuntime(t, dispatcher)
	if got := maxConn.rt.get(); got != rt {
		t.Fatalf("tree middleware runtime = %p, want %p", got, rt)
	}
}

func TestNewRuntimeBindsGuardedCodeDispatcher(t *testing.T) {
	tree := new(HandlerTree)
	tree.UseGuard(0, 0, cove.ExprFalse[ConnContext]())
	tree.Register(0x0042, NoopHandler{})
	tree.Build()

	ctxMap := NewConnContextMap()
	dispatcher := NewGuardedCodeDispatcher(
		tree,
		NoopHandler{},
		func([]byte) EventCode { return 0x0042 },
		ctxMap,
		nil,
	)
	rt := newBindingRuntime(t, dispatcher)
	if dispatcher.rt != rt {
		t.Fatalf("dispatcher runtime = %p, want %p", dispatcher.rt, rt)
	}

	const conn = Conn(42)
	cc := NewConnContext(conn, 7)
	ctxMap.entries[conn] = &cc
	if rt.connBufs == nil {
		rt.connBufs = make(map[Conn][]byte)
	}
	if rt.closing == nil {
		rt.closing = make(map[Conn]struct{})
	}
	rt.connBufs[conn] = nil
	closed := Conn(-1)
	rt.closeStarter = func(got Conn) error {
		closed = got
		delete(rt.closing, got)
		return nil
	}
	dispatcher.HandleData(context.Background(), conn, nil)
	if closed != conn {
		t.Fatalf("closed conn = %d, want %d", closed, conn)
	}
}

func TestRuntimeRefBindRuntimeNilSafeAndIdempotent(t *testing.T) {
	var nilRef *runtimeRef
	nilRef.bindRuntime(&Runtime{})
	if got := nilRef.get(); got != nil {
		t.Fatalf("nil runtimeRef get = %p, want nil", got)
	}

	ref := newRuntimeRef(nil)
	first := &Runtime{}
	ref.bindRuntime(first)
	if got := ref.get(); got != first {
		t.Fatalf("runtime after first bind = %p, want %p", got, first)
	}
	ref.bindRuntime(first)
	if got := ref.get(); got != first {
		t.Fatalf("runtime after repeated bind = %p, want %p", got, first)
	}
}

func TestBindAnyRuntimeSkipsCyclesAndTraversesNonPointers(t *testing.T) {
	rt := &Runtime{}
	leaf := &testRuntimeBinder{}
	root := &cycleRuntimeNode{leaf: leaf}
	root.self = root

	bindAnyRuntime(root, rt, make(map[runtimeNodeID]struct{}))
	if root.binds != 1 {
		t.Fatalf("root binds = %d, want 1", root.binds)
	}
	if leaf.binds != 1 {
		t.Fatalf("leaf binds = %d, want 1", leaf.binds)
	}
	if root.rt != rt || leaf.rt != rt {
		t.Fatalf("runtime not propagated through cycle-safe graph")
	}
}

func TestBindAnyRuntimeDistinguishesSameAddressDifferentTypes(t *testing.T) {
	rt := &Runtime{}
	root := new(firstFieldRuntimeContainer)
	if reflect.ValueOf(root).Pointer() != reflect.ValueOf(&root.leaf).Pointer() {
		t.Fatal("test requires the first field to share its container address")
	}

	bindAnyRuntime(root, rt, make(map[runtimeNodeID]struct{}))
	if root.leaf.binds != 1 || root.leaf.rt != rt {
		t.Fatalf("first-field leaf = {binds:%d rt:%p}, want {binds:1 rt:%p}", root.leaf.binds, root.leaf.rt, rt)
	}
}

func TestValidateAnyRuntimeDistinguishesSameAddressDifferentTypes(t *testing.T) {
	root := new(firstFieldInvalidContainer)
	if reflect.ValueOf(root).Pointer() != reflect.ValueOf(&root.child).Pointer() {
		t.Fatal("test requires the first field to share its container address")
	}

	err := validateAnyRuntime(root, nil, make(map[runtimeNodeID]struct{}))
	if !errors.Is(err, ErrInvalidHandlerGraph) {
		t.Fatalf("validateAnyRuntime err = %v, want %v", err, ErrInvalidHandlerGraph)
	}
}

type testRuntimeBinder struct {
	rt    *Runtime
	binds int
}

func (b *testRuntimeBinder) boundRuntime() *Runtime { return b.rt }

func (b *testRuntimeBinder) bindRuntime(rt *Runtime) {
	b.rt = rt
	b.binds++
}

type cycleRuntimeNode struct {
	testRuntimeBinder
	self *cycleRuntimeNode
	leaf *testRuntimeBinder
}

func (n *cycleRuntimeNode) runtimeChildren() []any {
	return []any{n.self, n.leaf, valueRuntimeChildren{child: n.leaf}}
}

type firstFieldRuntimeContainer struct {
	leaf testRuntimeBinder
}

func (n *firstFieldRuntimeContainer) runtimeChildren() []any {
	return []any{&n.leaf}
}

type firstFieldInvalidContainer struct {
	child firstFieldInvalidChild
}

func (n *firstFieldInvalidContainer) runtimeChildren() []any {
	return []any{&n.child}
}

type firstFieldInvalidChild struct{}

func (*firstFieldInvalidChild) runtimeChildren() []any {
	return []any{nil}
}

type valueRuntimeChildren struct {
	child *testRuntimeBinder
}

func (v valueRuntimeChildren) runtimeChildren() []any {
	return []any{v.child}
}

type lateRecursiveValueContainer struct{}

func (lateRecursiveValueContainer) RuntimeChildren() []any {
	return []any{lateRecursiveValueContainer{}}
}
