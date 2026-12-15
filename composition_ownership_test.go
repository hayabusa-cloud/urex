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
	"code.hybscloud.com/uring"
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

func bindingTestRing(o *uring.Options) {
	o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18
}

type panickingBinder struct{ publicRuntimeBinder }

func (h *panickingBinder) BindRuntime(rt *urex.Runtime) {
	h.rt = rt
	panic(h)
}

func TestNewRuntimeReleasesRingOnBinderPanic(t *testing.T) {
	h := new(panickingBinder)
	func() {
		defer func() {
			if got := recover(); got != h {
				t.Fatalf("binder panic = %v, want %p", got, h)
			}
		}()
		if rt, _ := urex.NewRuntime(h, urex.RuntimeOptions{Options: []uring.OptionFunc{bindingTestRing}}); rt != nil {
			rt.Stop()
		}
	}()
	if fd := h.rt.Ring().RingFD(); fd >= 0 {
		h.rt.Ring().Stop()
		t.Fatalf("failed construction retained ring fd %d", fd)
	}
}

func TestNewRuntimeRejectsValueContainerAddedDuringOption(t *testing.T) {
	type wrapper struct{ *urex.CodeDispatcher }
	mux := new(urex.ServeMux)
	fresh := new(publicRuntimeBinder)
	calls := 0
	dispatcher := urex.NewCodeDispatcher(new(urex.HandlerTree), fresh, func([]byte) urex.EventCode {
		calls++
		return 1
	})
	opts := urex.RuntimeOptions{Options: []uring.OptionFunc{bindingTestRing, func(*uring.Options) {
		mux.Handle(wrapper{dispatcher})
	}}}
	rt, err := urex.NewRuntime(mux, opts)
	if rt != nil {
		rt.Stop()
		t.Fatal("accepted a value wrapper added during setup")
	}
	if !errors.Is(err, urex.ErrInvalidHandlerGraph) || fresh.rt != nil {
		t.Fatalf("err=%v fallback owner=%p", err, fresh.rt)
	}
	// The option's registration survives rejection of the outer runtime.
	mux.HandleData(t.Context(), 1, nil)
	if calls != 1 {
		t.Fatalf("standalone calls after option = %d, want 1", calls)
	}
}

func TestNewRuntimeContextBindingOrder(t *testing.T) {
	mux := new(urex.ServeMux)
	first := newLifetimeRuntime(t, mux)
	for _, when := range []string{"before", "during", "after"} {
		t.Run(when, func(t *testing.T) {
			m := urex.NewConnContextMap()
			reader := urex.GuardExprMiddleware(nil, m, urex.RequireConnExpr("live", urex.IsAliveExpr()))
			fresh := new(publicRuntimeBinder)
			publisher := urex.WithConnContext(m)(fresh)
			if when == "before" {
				mux.Handle(reader(urex.NoopHandler{}))
			}
			calls := 0
			opts := urex.RuntimeOptions{Options: []uring.OptionFunc{bindingTestRing, func(*uring.Options) {
				calls++
				if when == "during" {
					mux.Handle(reader(urex.NoopHandler{}))
				}
			}}}
			rt, err := urex.NewRuntime(publisher, opts)
			if rt != nil {
				defer rt.Stop()
			}
			if when == "after" {
				if err != nil || rt == nil || fresh.rt != rt || calls != 1 {
					t.Fatalf("runtime=%p err=%v owner=%p calls=%d", rt, err, fresh.rt, calls)
				}
				rejectForeignHandler(t, mux, reader(urex.NoopHandler{}))
				return
			}
			if rt != nil || !errors.Is(err, urex.ErrHandlerBound) || fresh.rt != nil {
				t.Fatalf("runtime=%p err=%v owner=%p", rt, err, fresh.rt)
			}
			if when == "before" && calls != 0 || when == "during" && calls != 1 {
				t.Fatalf("option ran %d times", calls)
			}
			// The reader's owner can still claim the entire rejected graph.
			mux.Handle(publisher)
			if fresh.rt != first {
				t.Fatal("publisher did not join the original owner")
			}
		})
	}
}

func TestNewRuntimeProviderBoundDuringOption(t *testing.T) {
	policy := func(t *testing.T) *urex.Policy[int] {
		t.Helper()
		p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, shared := range []string{"policy", "framed", "stream"} {
		t.Run(shared, func(t *testing.T) {
			inner := urex.RuntimeOptions{Policy: policy(t), Options: []uring.OptionFunc{bindingTestRing}}
			var err error
			switch shared {
			case "framed":
				inner.Framed, err = urex.NewFramed(urex.FramedOptions{Residents: 1})
			case "stream":
				inner.Stream, err = urex.NewByteStream(urex.ByteStreamOptions{Residents: 1})
			}
			if err != nil {
				t.Fatal(err)
			}
			outer := inner
			if shared != "policy" {
				outer.Policy = policy(t)
			}
			outer.Options = []uring.OptionFunc{bindingTestRing, func(*uring.Options) {
				rt, err := urex.NewRuntime(nil, inner)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(rt.Stop)
			}}
			fresh := new(publicRuntimeBinder)
			rt, err := urex.NewRuntime(fresh, outer)
			if rt != nil {
				rt.Stop()
			}
			if rt != nil || !errors.Is(err, urex.ErrHandlerBound) || fresh.rt != nil {
				t.Fatalf("runtime=%p err=%v owner=%p", rt, err, fresh.rt)
			}
		})
	}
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
	for _, h := range []urex.Handler{
		new(legacyRuntimeBinder), legacyRuntimeBinder{}, publicRuntimeBinder{},
		valueConnFinalizer{}, countedConnFinalizer{}, publicRuntimeContainer{child: urex.NoopHandler{}},
	} {
		opts := urex.RuntimeOptions{Options: []uring.OptionFunc{func(*uring.Options) {
			t.Fatalf("%T reached ring setup", h)
		}}}
		rt, err := urex.NewRuntime(h, opts)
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

func TestPromotedFinalizerRegistration(t *testing.T) {
	type wrapper struct{ *countedConnFinalizer }
	child := &countedConnFinalizer{calls: make(map[urex.Conn]int)}
	parent := &wrapper{child}
	mux := new(urex.ServeMux)
	mux.Handle(parent)
	rt := newLifetimeRuntime(t, mux)
	mux.Handle(child)
	mux.Handle(parent)

	peer := lifetimePeer(t)
	conn, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	// The wrapper and child each register once. Both calls reach child.
	if got := child.calls[conn]; got != 2 {
		t.Fatalf("finalizer calls = %d, want 2", got)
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
