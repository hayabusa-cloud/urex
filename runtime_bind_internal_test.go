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

func TestBindRuntimeGraphNilInputs(t *testing.T) {
	bindRuntimeGraph(nil, &Runtime{})
	bindRuntimeGraph(NoopHandler{}, nil)
}

func TestRuntimeServiceBinding(t *testing.T) {
	type host struct {
		NoopHandler
		*Datagrams
	}
	type services struct {
		NoopHandler
		*Driver
		*Datagrams
	}
	d, err := NewDriver(DriverOptions{Step: func(time.Time, bool) DriverState { return DriverState{} }})
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewDatagrams(DatagramOptions{Receives: 1, Records: 1, MaxPacket: 64})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []*services{
		{Datagrams: p}, {Driver: new(Driver), Datagrams: p},
		{Driver: d}, {Driver: d, Datagrams: new(Datagrams)},
	} {
		if err := validateRuntimeGraph(h); err != ErrInvalidHandlerGraph {
			t.Fatalf("unprovisioned driver %p or host %p: %v", h.Driver, h.Datagrams, err)
		}
	}

	other := &ServeMux{rt: new(Runtime)}
	reject := func(want error) {
		t.Helper()
		defer func() {
			if got := recover(); got != want {
				t.Fatalf("late host registration: got %v, want %v", got, want)
			}
			if len(other.registered) != 0 || len(other.rt.datagrams) != 0 {
				t.Fatal("rejection installed a handler or host")
			}
		}()
		other.Handle(&host{Datagrams: p})
	}
	reject(ErrInvalidHandlerGraph)

	rt := new(Runtime)
	mux := new(ServeMux)
	mux.Handle(&host{Datagrams: p})
	graph := Apply(mux, d.Middleware(), p.Middleware())
	if err := validateRuntimeGraph(graph); err != nil {
		t.Fatal(err)
	}
	bindRuntimeGraph(graph, rt)
	mux.Handle(&services{Driver: d, Datagrams: p})
	reject(ErrHandlerBound)
	if len(rt.drivers) != 1 || rt.drivers[0] != d || len(rt.datagrams) != 1 || rt.datagrams[0] != p {
		t.Fatalf("service slots: %d drivers, %d datagram hosts", len(rt.drivers), len(rt.datagrams))
	}
	if d.runtime != rt || p.runtime != rt {
		t.Fatal("another mux changed service ownership")
	}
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

	rt := newInternalTestRuntime(t, CombineHandlers(echo, forward, eff, session))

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

	rt := newInternalTestRuntime(t, handler)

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

func TestSharedConnContextDelivery(t *testing.T) {
	for _, mode := range []string{"forward", "suppress"} {
		t.Run(mode, func(t *testing.T) {
			const conn = Conn(7)
			m := NewConnContextMap()
			var original *ConnContext
			var seen string
			observe := func(stage string) {
				if original == nil || m.Lookup(conn) != original || m.Len() != 1 {
					t.Errorf("%s lost the original context", stage)
				}
				seen += stage
			}
			first := new(ServeMux)
			first.OnAccept(func(context.Context, Conn, Listener) { original = m.Lookup(conn) })
			first.OnDisconnect(func(context.Context, Conn) { observe("first ") })
			outer := DisconnectMiddleware(func(next Handler) func(context.Context, Conn) {
				return func(ctx context.Context, c Conn) {
					if mode == "forward" {
						next.HandleDisconnect(ctx, c)
					}
					observe("outer ")
				}
			})
			root := new(ServeMux)
			root.Handle(outer(WithConnContext(m)(first)))
			rt := newDispatchRuntimeForTest(root, conn)
			rt.closeStarter = func(Conn) error {
				if m.Lookup(conn) != nil || m.Len() != 0 {
					t.Error("metadata still present at physical close")
				}
				seen += "close"
				return nil
			}

			// Register another path to the same map after the graph is bound.
			second := new(ServeMux)
			second.OnAccept(func(ctx context.Context, _ Conn, _ Listener) {
				observe("accept ")
				if cc, ok := ConnContextFrom(ctx); !ok || original == nil || cc != *original {
					t.Error("accept context differs from the shared entry")
				}
			})
			second.OnDisconnect(func(context.Context, Conn) { observe("second ") })
			root.Handle(WithConnContext(m)(second))
			if n := len(rt.disconnectFinalizers); n != 1 {
				t.Errorf("shared map registered %d finalizers, want one", n)
			}
			root.HandleAccept(t.Context(), conn, 3)
			if err := rt.Close(conn); err != nil {
				t.Fatal(err)
			}
			want := "accept outer second close"
			if mode == "forward" {
				want = "accept first outer second close"
			}
			if seen != want {
				t.Fatalf("callbacks %q, want %q", seen, want)
			}
		})
	}
}

func TestSharedConnContextOwner(t *testing.T) {
	m := NewConnContextMap()
	wrap := WithConnContext(m)
	rt := newDispatchRuntimeForTest(wrap(NoopHandler{}), 1)
	other := wrap(NoopHandler{})
	if err := validateAnyRuntime(other, rt, make(map[runtimeNodeID]struct{})); err != nil {
		t.Fatalf("same runtime rejected a second wrapper: %v", err)
	}
	if err := validateRuntimeGraph(other); !errors.Is(err, ErrHandlerBound) {
		t.Fatalf("new runtime with the same map: got %v, want ErrHandlerBound", err)
	}
	if err := validateAnyRuntime(other, new(Runtime), make(map[runtimeNodeID]struct{})); !errors.Is(err, ErrHandlerBound) {
		t.Fatalf("late registration in another runtime: got %v, want ErrHandlerBound", err)
	}
}

func TestConnContextReaderBeforePublisher(t *testing.T) {
	const conn = Conn(1)
	ctx := t.Context()
	m := NewConnContextMap()
	root := new(ServeMux)
	root.Handle(GuardExprMiddleware(nil, m, RequireConnExpr("live", IsAliveExpr()))(NoopHandler{}))
	rt := newDispatchRuntimeForTest(root, conn)
	if n := len(rt.disconnectFinalizers); n != 0 {
		t.Fatalf("reader installed %d cleanup hooks", n)
	}

	// Binding a reader must not take cleanup away from an unregistered wrapper.
	wrap := WithConnContext(m)
	publisher := wrap(NoopHandler{})
	publisher.HandleAccept(ctx, conn, 1)
	publisher.HandleDisconnect(ctx, conn)
	if m.Len() != 0 {
		t.Fatal("standalone disconnect left an entry")
	}

	root.Handle(publisher)
	root.Handle(wrap(NoopHandler{}))
	if n := len(rt.disconnectFinalizers); n != 1 {
		t.Fatalf("two publishers installed %d cleanup hooks, want one", n)
	}
	root.HandleAccept(ctx, conn, 2)
	if cc := m.Lookup(conn); cc == nil || cc.Listener != 2 {
		t.Fatalf("published entry = %+v", cc)
	}
	rt.notifyDisconnect(ctx, conn)
	if m.Len() != 0 {
		t.Fatal("runtime disconnect left an entry")
	}
}

func TestSharedConnContextAllocs(t *testing.T) {
	const conn = Conn(1)
	m := NewConnContextMap()
	wrap := WithConnContext(m)
	h := CombineHandlers(wrap(NoopHandler{}), wrap(NoopHandler{}))
	rt := newDispatchRuntimeForTest(h, conn)
	ctx := t.Context()
	h.HandleAccept(ctx, conn, 0)
	data := []byte("x")
	deliver := func() { h.HandleData(ctx, conn, data) }
	if n := FirstUseAllocs(deliver); n != 0 {
		t.Fatalf("first data delivery allocated %v times", n)
	}
	if n := testing.AllocsPerRun(100, deliver); n != 0 {
		t.Fatalf("data delivery allocated %v times per call", n)
	}
	if n := FirstUseAllocs(func() { rt.notifyDisconnect(ctx, conn) }); n != 0 || m.Len() != 0 {
		t.Fatalf("disconnect allocated %v times and left %d entries", n, m.Len())
	}
}

func TestTrackingSharedAccept(t *testing.T) {
	const conn, other = Conn(0), Conn(1)
	var starts, calls int
	track, ps := ConnectionTrackingMiddleware(func(Conn) int {
		starts++
		return starts
	})
	root, app := new(ServeMux), new(ServeMux)
	shared := track(app)
	root.Handle(shared)
	rt := protocolReuseRuntime(root, conn)
	// Both an alias and a fresh installation join the bound graph.
	root.Handle(shared)
	root.Handle(track(app))
	independent, second := ConnectionTrackingMiddleware(func(Conn) int { return 7 })
	root.Handle(independent(NoopHandler{}))
	app.OnAccept(func(_ context.Context, c Conn, l Listener) {
		calls++
		if l == 1 && calls == 1 {
			if p, ok := ps.Remove(c); !ok || p.Userdata() != 1 {
				t.Fatal("missing first participant")
			}
			if err := rt.Close(other); err != nil {
				t.Fatal(err)
			}
		}
	})

	rt.openConn(other)
	rt.handler.HandleAccept(t.Context(), conn, 1)
	if starts != 1 || calls != 3 || ps.Len() != 0 || second.Len() != 1 {
		t.Fatalf("starts=%d calls=%d membership=(%d,%d)", starts, calls, ps.Len(), second.Len())
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	if second.Len() != 0 {
		t.Fatal("suppressed disconnect left a participant")
	}
	rt.openConn(conn)
	rt.handler.HandleAccept(t.Context(), conn, 2)
	if p, ok := ps.Get(conn); !ok || p.Userdata() != 2 || starts != 2 || calls != 6 || second.Len() != 1 {
		t.Fatalf("reuse starts=%d calls=%d participant=%v second=%d", starts, calls, p, second.Len())
	}
}

func TestTrackingIndependentRuntimeVisits(t *testing.T) {
	var starts, calls int
	track, ps := ConnectionTrackingMiddleware(func(c Conn) Conn {
		starts++
		return c
	})
	// One runtime can make progress inside another runtime's callback.
	inner := protocolReuseRuntime(track(NoopHandler{}), 2)
	app := new(ServeMux)
	app.OnAccept(func(ctx context.Context, _ Conn, _ Listener) {
		calls++
		if calls == 1 {
			inner.handler.HandleAccept(ctx, 2, 0)
			if ps.Len() != 2 {
				t.Fatal("missing participant from one runtime")
			}
			if err := inner.Close(2); err != nil {
				t.Fatal(err)
			}
		}
	})
	outer := protocolReuseRuntime(CombineHandlers(track(app), track(app)), 1)
	outer.handler.HandleAccept(t.Context(), 1, 0)
	if _, ok := ps.Get(1); !ok || starts != 2 || calls != 2 || ps.Len() != 1 {
		t.Fatalf("starts=%d calls=%d membership=%d", starts, calls, ps.Len())
	}
}

func TestTrackingRepeatedVisitAllocs(t *testing.T) {
	starts := 0
	track, _ := ConnectionTrackingMiddleware(func(Conn) int {
		starts++
		return starts
	})
	first, second := track(NoopHandler{}), track(NoopHandler{})
	newDispatchRuntimeForTest(CombineHandlers(first, second), 1)
	ctx := t.Context()
	first.HandleAccept(ctx, 1, 0)
	if n := testing.AllocsPerRun(100, func() { second.HandleAccept(ctx, 1, 0) }); n != 0 || starts != 1 {
		t.Fatalf("repeated visit allocated %v times per call, total starts=%d", n, starts)
	}
}

func TestConnectionCleanupBeforeGraphBinding(t *testing.T) {
	// A constructor can supply close authority before this chain belongs
	// to the runtime's finalizer list.
	rt := new(Runtime)
	idle := IdleTimeoutMiddleware(time.Second, rt)(NoopHandler{}).(*idleTimeoutHandler)
	limit := MaxConnectionsMiddleware(2, rt)(idle).(*maxConnHandler)
	ctx := t.Context()
	limit.HandleAccept(ctx, 1, 0)
	limit.HandleConnect(ctx, 2)
	if len(limit.conns) != 2 || len(idle.lastSeen) != 2 {
		t.Fatal("standalone chain did not admit both connections")
	}
	limit.HandleDisconnect(ctx, 1)
	limit.HandleClose(ctx, 2)
	if len(limit.conns) != 0 || len(idle.lastSeen) != 0 {
		t.Fatal("supplying a runtime disabled standalone cleanup")
	}
}

func TestNewRuntimeBindsEffMiddlewareGraph(t *testing.T) {
	downstream := NewEchoHandler(nil)
	handler := EffMiddleware(nil, func(Conn, *Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})(downstream)

	rt := newInternalTestRuntime(t, handler)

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
	rt := newInternalTestRuntime(t, mux)

	echo := NewEchoHandler(nil)
	mux.Handle(echo)
	if got := echo.rt.get(); got != rt {
		t.Fatalf("echo runtime = %p, want %p", got, rt)
	}
}

func TestServeMuxRejectsInvalidHandlerGraphAfterRuntimeBinding(t *testing.T) {
	rt := new(Runtime)
	mux := &ServeMux{rt: rt}
	for _, child := range []any{lateRecursiveValueContainer{}, valueRuntimeChildren{}} {
		candidate := new(ServeMux)
		candidate.Handle(MaxConnectionsMiddleware(1, nil)(NoopHandler{}))
		candidate.HandleAny(child)
		func() {
			defer func() {
				if got := recover(); got != ErrInvalidHandlerGraph {
					t.Fatalf("%T: panic = %v, want ErrInvalidHandlerGraph", child, got)
				}
			}()
			mux.Handle(candidate)
		}()
		if candidate.rt != nil || len(rt.boundNodes) != 0 || len(rt.connFinalizers) != 0 ||
			len(mux.registered) != 0 || len(mux.onData) != 0 {
			t.Fatalf("%T: rejection installed part of the graph", child)
		}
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
	rt := newInternalTestRuntime(t, dispatcher)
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
	rt := newInternalTestRuntime(t, dispatcher)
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
	rt.openConn(conn)
	closed := Conn(-1)
	rt.closeStarter = func(got Conn) error {
		closed = got
		delete(rt.sends, got)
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

func TestBindAnyRuntimeTraversesBothChildInterfaces(t *testing.T) {
	root := new(cycleRuntimeNode)
	rt := new(Runtime)
	for _, child := range []*testRuntimeBinder{&root.private, &root.public} {
		child.rt = rt
		if err := validateRuntimeGraph(root); err != ErrHandlerBound {
			t.Fatalf("bound child: got %v, want ErrHandlerBound", err)
		}
		child.rt = nil
	}
	if err := validateRuntimeGraph(root); err != nil {
		t.Fatal(err)
	}
	bindRuntimeGraph(root, rt)
	for _, node := range []*testRuntimeBinder{&root.testRuntimeBinder, &root.private, &root.public} {
		if node.binds != 1 || node.rt != rt {
			t.Fatalf("node %p: binds=%d owner=%p, want 1 and %p", node, node.binds, node.rt, rt)
		}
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

func (b *testRuntimeBinder) runtimeOwner() (*Runtime, bool) { return b.rt, true }

func (b *testRuntimeBinder) bindRuntime(rt *Runtime) {
	b.rt = rt
	b.binds++
}

type cycleRuntimeNode struct {
	NoopHandler
	testRuntimeBinder
	private, public testRuntimeBinder
}

func (n *cycleRuntimeNode) runtimeChildren() []any {
	return []any{n, &n.private, NoopHandler{}}
}

func (n *cycleRuntimeNode) RuntimeChildren() []any {
	return []any{&n.public, n}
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

type valueRuntimeChildren struct{}

func (valueRuntimeChildren) runtimeChildren() []any {
	panic("validation traversed a value provider")
}

type lateRecursiveValueContainer struct{}

func (lateRecursiveValueContainer) RuntimeChildren() []any {
	return []any{lateRecursiveValueContainer{}}
}
