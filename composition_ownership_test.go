// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex"
)

func TestSetupOptions(t *testing.T) {
	checkOptions(t, func(opts ...urex.EffOption) { urex.NewEffHandler(nil, nil, opts...) })
	checkOptions(t, func(opts ...urex.SessionOption) { urex.NewSessionHandler(nil, nil, opts...) })
	checkOptions(t, func(opts ...urex.MessageBoundaryOption) { urex.MessageBoundaryMiddleware(nil, opts...) })
	checkOptions(t, func(opts ...framer.Option) { urex.FramerMiddleware(opts...) })
}

func checkOptions[O ~func(*T), T any](t *testing.T, install func(...O)) {
	t.Helper()
	var calls string
	var opts []O
	opts = []O{
		func(*T) {
			calls += "a"
			opts[1] = func(*T) { calls += "x" }
		},
		func(*T) { calls += "b" },
	}
	install(opts...)
	install(opts...)
	if calls != "abax" {
		t.Fatalf("%T calls = %q, want abax", opts, calls)
	}
}

func TestRuntimeRejectsSharedHandlerBeforeBinding(t *testing.T) {
	echo := urex.NewEchoHandler(nil)
	events := new(urex.ServeMux)
	written := 0
	events.OnWritten(func(context.Context, urex.Conn, int) { written++ })
	first := newLifetimeRuntime(t, urex.CombineHandlers(events, echo))
	fresh := new(publicRuntimeBinder)
	rejected, err := urex.NewRuntime(urex.CombineHandlers(fresh, echo), urex.DefaultRuntimeOptions())
	if rejected != nil {
		rejected.Stop()
		t.Fatal("accepted a handler owned by another runtime")
	}
	if !errors.Is(err, urex.ErrHandlerBound) || fresh.BoundRuntime() != nil {
		t.Fatalf("rejected graph: error=%v fresh owner=%p", err, fresh.BoundRuntime())
	}

	client := lifetimeClient(t, first)
	if _, err := client.Write([]byte("echo")); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, first, func() bool { return written == 1 })
	if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var got [4]byte
	if _, err := io.ReadFull(client, got[:]); err != nil || string(got[:]) != "echo" {
		t.Fatalf("original runtime echo = %q, error=%v", got, err)
	}
	if err := first.Shutdown(); err != nil {
		t.Fatal(err)
	}
	rejected, err = urex.NewRuntime(echo, urex.DefaultRuntimeOptions())
	if rejected != nil {
		rejected.Stop()
		t.Fatal("accepted a previously bound handler after shutdown")
	}
	if !errors.Is(err, urex.ErrHandlerBound) {
		t.Fatalf("binding after shutdown = %v, want ErrHandlerBound", err)
	}
}

func TestRuntimeRejectsSharedPublicBinder(t *testing.T) {
	leaf := new(publicRuntimeBinder)
	first := newLifetimeRuntime(t, &publicRuntimeContainer{child: leaf})
	fresh := new(publicRuntimeBinder)
	rejected, err := urex.NewRuntime(urex.CombineHandlers(fresh, leaf), urex.DefaultRuntimeOptions())
	if rejected != nil {
		rejected.Stop()
		t.Fatal("accepted a public binder owned by another runtime")
	}
	if !errors.Is(err, urex.ErrHandlerBound) || fresh.rt != nil || leaf.rt != first {
		t.Fatalf("binding rejection mutated graph: err=%v fresh=%p leaf=%p", err, fresh.rt, leaf.rt)
	}
}

func TestConnContextBindingAcrossRuntimes(t *testing.T) {
	root, foreign := new(urex.ServeMux), new(urex.ServeMux)
	owner := newLifetimeRuntime(t, root)
	newLifetimeRuntime(t, foreign)
	for _, reader := range []string{"guard", "expr", "dispatcher"} {
		for _, first := range []string{"reader", "publisher"} {
			t.Run(reader+"/"+first, func(t *testing.T) {
				m := urex.NewConnContextMap()
				next := urex.NoopHandler{}
				var read urex.Handler
				switch reader {
				case "guard":
					read = urex.GuardMiddleware(nil, m, urex.RequireConn("live", urex.IsAlive()))(next)
				case "expr":
					read = urex.GuardExprMiddleware(nil, m, urex.RequireConnExpr("live", urex.IsAliveExpr()))(next)
				case "dispatcher":
					tree := new(urex.HandlerTree)
					tree.UseGuard(0, 0, urex.IsAliveExpr())
					tree.Register(1, next)
					tree.Build()
					read = urex.NewGuardedCodeDispatcher(tree, next, func([]byte) urex.EventCode { return 1 }, m, nil)
				}
				a, b := read, urex.WithConnContext(m)(next)
				if first == "publisher" {
					a, b = b, a
				}
				root.Handle(a)
				fresh := new(publicRuntimeBinder)
				recorder := new(urex.ServeMux)
				called := false
				recorder.OnDisconnect(func(context.Context, urex.Conn) { called = true })
				graph := urex.CombineHandlers(fresh, recorder, b)
				rt, err := urex.NewRuntime(graph, urex.DefaultRuntimeOptions())
				if rt != nil {
					rt.Stop()
					t.Fatal("accepted a map bound to another runtime")
				}
				if !errors.Is(err, urex.ErrHandlerBound) || fresh.rt != nil {
					t.Fatalf("new runtime: err=%v fresh owner=%p", err, fresh.rt)
				}
				rejectForeignHandler(t, foreign, graph)
				foreign.HandleDisconnect(t.Context(), 7)
				if fresh.rt != nil || called {
					t.Fatal("late rejection changed ownership or installed a callback")
				}
				root.Handle(graph)
				if fresh.rt != owner {
					t.Fatal("owner did not accept the same graph")
				}
			})
		}
	}
}

func rejectForeignHandler(t *testing.T, mux *urex.ServeMux, h urex.Handler) {
	t.Helper()
	defer func() {
		got, ok := recover().(error)
		if !ok || !errors.Is(got, urex.ErrHandlerBound) {
			t.Fatalf("late registration panic = %v, want ErrHandlerBound", got)
		}
	}()
	mux.Handle(h)
}

func TestServeMuxRejectsForeignBindingBeforeRegistration(t *testing.T) {
	leaf := new(publicRuntimeBinder)
	first := newLifetimeRuntime(t, leaf)
	mux := new(urex.ServeMux)
	second := newLifetimeRuntime(t, mux)
	fresh := new(publicRuntimeBinder)
	called := false
	recorder := new(urex.ServeMux)
	recorder.OnData(func(context.Context, urex.Conn, []byte) { called = true })
	rejectForeignHandler(t, mux, urex.CombineHandlers(fresh, recorder, leaf))
	if fresh.rt != nil || leaf.rt != first {
		t.Fatal("rejected registration changed runtime ownership")
	}
	// A rejected registration must not leave callbacks in the mux either.
	mux.HandleData(context.Background(), 0, nil)
	if called {
		t.Fatal("rejected graph was registered")
	}
	mux.Handle(fresh)
	mux.Handle(fresh)
	if fresh.rt != second {
		t.Fatal("same-runtime registration did not preserve binding")
	}
}

type legacyRuntimeBinder struct{ urex.NoopHandler }

func (*legacyRuntimeBinder) BindRuntime(*urex.Runtime) {}

type valueConnFinalizer struct{ urex.NoopHandler }

func (valueConnFinalizer) FinalizeConn(urex.Conn) {}

func TestRuntimeRejectsUninspectableBindingAndFinalizerIdentity(t *testing.T) {
	for _, h := range []urex.Handler{new(legacyRuntimeBinder), valueConnFinalizer{}} {
		rt, err := urex.NewRuntime(h, urex.DefaultRuntimeOptions())
		if rt != nil {
			rt.Stop()
			t.Fatalf("accepted invalid graph node %T", h)
		}
		if !errors.Is(err, urex.ErrInvalidHandlerGraph) {
			t.Fatalf("node %T: error=%v, want ErrInvalidHandlerGraph", h, err)
		}
	}
}

type countedConnFinalizer struct {
	urex.NoopHandler
	calls map[urex.Conn]int
}

func (f *countedConnFinalizer) FinalizeConn(conn urex.Conn) { f.calls[conn]++ }

func TestRuntimeFinalizesReachableStateOnceBeforeEvents(t *testing.T) {
	f := &countedConnFinalizer{calls: make(map[urex.Conn]int)}
	mux := new(urex.ServeMux)
	mux.Handle(f)
	mux.Handle(&publicRuntimeContainer{child: f})
	disconnects := 0
	mux.OnDisconnect(func(_ context.Context, conn urex.Conn) {
		disconnects++
		if f.calls[conn] != 1 {
			t.Errorf("finalizer calls before disconnect = %d, want 1", f.calls[conn])
		}
	})
	rt := newLifetimeRuntime(t, mux)
	mux.Handle(f) // Repeated late registration must not duplicate finalization.
	late := &countedConnFinalizer{calls: make(map[urex.Conn]int)}
	mux.Handle(late)
	peer := lifetimePeer(t)
	conn, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	remaining, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if f.calls[conn] != 1 || late.calls[conn] != 1 || f.calls[remaining] != 1 || late.calls[remaining] != 1 || disconnects != 2 {
		t.Fatalf("cleanup: initial=%v late=%v disconnects=%d", f.calls, late.calls, disconnects)
	}
}

func TestRuntimeFramingStateRetiresWithoutDisconnectDelivery(t *testing.T) {
	for _, kind := range []string{"boundary", "framer"} {
		for _, route := range []string{"tree", "suppressed"} {
			t.Run(kind+"/"+route, func(t *testing.T) {
				mw := urex.MessageBoundaryMiddleware(urex.LineBoundary())
				partial, fresh, want := []byte("stale"), []byte("fresh\n"), "fresh\n"
				if kind == "framer" {
					mw = urex.FramerMiddleware(framer.WithReadTCP())
					partial, fresh, want = []byte{5, 's', 't'}, []byte{5, 'f', 'r', 'e', 's', 'h'}, "fresh"
				}
				checkRetiredFraming(t, mw, route, partial, fresh, want)
			})
		}
	}
}

func checkRetiredFraming(t *testing.T, mw urex.Middleware, route string, partial, fresh []byte, want string) {
	t.Helper()
	var messages []string
	terminal := new(urex.ServeMux)
	terminal.OnData(func(_ context.Context, _ urex.Conn, data []byte) { messages = append(messages, string(data)) })
	terminal.OnDisconnect(func(context.Context, urex.Conn) { t.Error("unexpected routed disconnect") })
	events := new(urex.ServeMux)
	connected, closed, chunks := 0, 0, 0
	events.OnConnect(func(context.Context, urex.Conn) { connected++ })
	events.OnClose(func(context.Context, int32) { closed++ })
	events.OnData(func(context.Context, urex.Conn, []byte) { chunks++ })
	events.OnError(func(_ context.Context, err error) { t.Errorf("runtime error: %v", err) })
	var h urex.Handler
	if route == "tree" {
		tree := new(urex.HandlerTree)
		tree.Register(1, terminal)
		tree.Use(1, 16, mw)
		tree.Build()
		h = urex.NewCodeDispatcher(tree, urex.NoopHandler{}, func([]byte) urex.EventCode { return 1 })
	} else {
		h = urex.DisconnectMiddleware(func(urex.Handler) func(context.Context, urex.Conn) {
			return func(context.Context, urex.Conn) {}
		})(mw(terminal))
	}
	rt := newLifetimeRuntime(t, urex.CombineHandlers(events, h))
	peer := lifetimePeer(t)
	connect := func() (urex.Conn, net.Conn) {
		t.Helper()
		wantConnected := connected + 1
		conn, err := rt.Connect("tcp4", peer.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		pollLifetimeUntil(t, rt, func() bool { return connected == wantConnected })
		server, err := peer.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { server.Close() })
		return conn, server
	}
	old, server := connect()
	if _, err := server.Write(partial); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return chunks != 0 })
	if len(messages) != 0 {
		t.Fatalf("partial frame produced messages: %q", messages)
	}
	if err := rt.Close(old); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return closed == 1 })
	replacement, server := connect()
	if replacement != old {
		t.Fatalf("descriptor reuse required: old=%d new=%d", old, replacement)
	}
	if _, err := server.Write(fresh); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return len(messages) != 0 })
	if len(messages) != 1 || messages[0] != want {
		t.Fatalf("replacement messages = %q, want [%q]", messages, want)
	}
}
