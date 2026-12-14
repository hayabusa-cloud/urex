// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/framer"
	"code.hybscloud.com/iofd"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func newLifetimeRuntime(t *testing.T, h urex.Handler) *urex.Runtime {
	t.Helper()
	opts := urex.DefaultRuntimeOptions()
	opts.MaxPendingSendBytes, opts.MaxPendingSends = 1024, 8
	opts.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18
	}}
	rt, err := urex.NewRuntime(h, opts)
	if err != nil {
		t.Skipf("io_uring runtime unavailable: %v", err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return rt
}

func TestRuntimeCancellationWithFullContextPool(t *testing.T) {
	requireFull := func(t *testing.T, rt *urex.Runtime) {
		t.Helper()
		if spare := rt.Ring().ExtSQE(); spare != nil {
			rt.Ring().PutExtSQE(spare)
			t.Fatal("expected all ordinary request contexts to be in use")
		}
	}
	fillWithListeners := func(t *testing.T, rt *urex.Runtime) {
		t.Helper()
		for range uring.EntriesPico {
			if err := rt.Listen("tcp4", "127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
			if err := rt.Poll(); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
				t.Fatal(err)
			}
		}
		requireFull(t, rt)
	}
	t.Run("listener shutdown", func(t *testing.T) {
		rt := newLifetimeRuntime(t, nil)
		fillWithListeners(t, rt)
		if err := rt.Shutdown(); err != nil {
			t.Fatal(err)
		}
		if err := rt.Poll(); !errors.Is(err, urex.ErrClosed) {
			t.Fatalf("poll after shutdown: %v", err)
		}
	})
	t.Run("packet retirement while serving", func(t *testing.T) {
		rt, packets, _, _ := packetFixture(t, "udp4", urex.DatagramOptions{Receives: 1, Records: 1, MaxPacket: 64})
		fillWithListeners(t, rt)
		packets.Close()
		pollLifetimeUntil(t, rt, packets.Retired)
		// The listeners still hold the whole pool. Shutdown must reuse the
		// reserved cancellation context that just retired the UDP receive.
		requireFull(t, rt)
		if err := rt.Shutdown(); err != nil {
			t.Fatal(err)
		}
	})
}

func lifetimePeer(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func lifetimeClient(t *testing.T, rt *urex.Runtime) net.Conn {
	t.Helper()
	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
		t.Fatal(err)
	}
	client, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func pollLifetimeUntil(t testing.TB, rt *urex.Runtime, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ready() {
		if !time.Now().Before(deadline) {
			t.Fatal("connection event did not arrive")
		}
		if err := rt.Poll(); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
			t.Fatal(err)
		}
	}
}

func TestCloseReturnFromDisconnect(t *testing.T) {
	peer := lifetimePeer(t)
	var rt *urex.Runtime
	var repeated, closed, returned bool
	mux := new(urex.ServeMux)
	mux.OnConnect(func(_ context.Context, conn urex.Conn) {
		// The connect has completed and the first receive has yet to start.
		if err := rt.Close(conn); err != nil {
			t.Fatal(err)
		}
		if !closed {
			t.Fatal("initiating Close returned before HandleClose")
		}
		returned = true
	})
	mux.OnDisconnect(func(_ context.Context, conn urex.Conn) {
		if err := rt.Close(conn); err != nil {
			t.Fatal(err)
		}
		fd := iofd.NewFD(int(conn))
		if _, err := sock.GetPeername(&fd); err != nil {
			t.Fatalf("descriptor at repeated Close return: %v", err)
		}
		repeated = true
	})
	mux.OnClose(func(_ context.Context, raw int32) {
		if !repeated || closed {
			t.Fatal("unexpected HandleClose order")
		}
		fd := iofd.NewFD(int(raw))
		if _, err := sock.GetPeername(&fd); err != sock.ErrClosed {
			t.Fatalf("descriptor at HandleClose: got %v, want ErrClosed", err)
		}
		closed = true
	})
	mux.OnError(func(_ context.Context, err error) { t.Error(err) })
	rt = newLifetimeRuntime(t, mux)
	if _, err := rt.Connect("tcp4", peer.Addr().String()); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return returned })
}

func replaceLifetimeConn(t *testing.T, rt *urex.Runtime, conn urex.Conn, peer net.Listener) urex.Conn {
	t.Helper()
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	replacement, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if replacement != conn {
		t.Fatalf("fixture did not reuse descriptor: old=%d replacement=%d", conn, replacement)
	}
	return replacement
}

func requireLiveReplacement(t *testing.T, rt *urex.Runtime, conn urex.Conn) {
	t.Helper()
	err := rt.Send(conn, []byte("replacement"))
	if err != nil && !errors.Is(err, urex.ErrNotConnected) && !errors.Is(err, urex.ErrWouldBlock) {
		t.Fatalf("old callback retired replacement %d: %v", conn, err)
	}
}

func TestConnectionFanoutStopsAfterReuse(t *testing.T) {
	for _, mode := range []string{"mux", "combined", "effect", "effect-throw", "session", "filter-accept", "filter-reject", "tracking"} {
		t.Run(mode, func(t *testing.T) {
			peer := lifetimePeer(t)
			var rt *urex.Runtime
			var replacement urex.Conn
			replaced, stale := false, 0
			replace := func(conn urex.Conn) {
				replacement = replaceLifetimeConn(t, rt, conn, peer)
				replaced = true
			}
			retire := func(conn urex.Conn, next kont.Eff[struct{}]) kont.Eff[struct{}] {
				replace(conn)
				return kont.Bind(kont.Pure(conn), func(urex.Conn) kont.Eff[struct{}] {
					t.Error("started a retired protocol on the replacement")
					return next
				})
			}
			next := new(urex.ServeMux)
			next.OnAccept(func(context.Context, urex.Conn, urex.Listener) { stale++ })
			var handler urex.Handler
			var participants *urex.Participants[struct{}]
			switch mode {
			case "mux", "combined":
				first := new(urex.ServeMux)
				first.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) { replace(conn) })
				if mode == "mux" {
					first.Handle(next)
					handler = first
				} else {
					handler = urex.CombineHandlers(first, next)
				}
			case "effect":
				handler = urex.EffMiddleware(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
					return retire(conn, urex.RecvBind(conn, nil, func([]byte) kont.Eff[struct{}] {
						return kont.Pure(struct{}{})
					}))
				})(next)
			case "effect-throw":
				var ambient urex.Conn
				cause := errors.New("protocol failed")
				handler = urex.EffMiddleware(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
					ambient = conn
					return urex.ThrowProtocol(conn, cause)
				})(next)
				next.OnError(func(_ context.Context, err error) {
					pe, ok := err.(*urex.ProtocolError)
					if !ok || pe == nil || pe.Conn != ambient || pe.Err != cause {
						t.Fatalf("protocol report = %v, want connection %d and cause %v", err, ambient, cause)
					}
					if replaced {
						t.Fatal("reported the protocol error twice")
					}
					replace(ambient)
				})
			case "session":
				handler = urex.SessionMiddleware(func(conn urex.Conn, _ *sess.Endpoint) kont.Eff[struct{}] {
					return retire(conn, sess.RecvBind(func(int) kont.Eff[struct{}] {
						return kont.Pure(struct{}{})
					}))
				})(next)
			case "filter-accept", "filter-reject":
				handler = urex.AcceptFilterMiddleware(nil, func(conn urex.Conn, _ urex.Listener) bool {
					replace(conn)
					return mode == "filter-accept"
				})(next)
			case "tracking":
				var mw urex.Middleware
				mw, participants = urex.ConnectionTrackingMiddleware(func(conn urex.Conn) struct{} {
					replace(conn)
					return struct{}{}
				})
				handler = mw(next)
			}
			rt = newLifetimeRuntime(t, handler)
			lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return replaced })
			if stale != 0 {
				t.Fatalf("delivered %d stale accept events", stale)
			}
			if participants != nil && participants.Len() != 0 {
				t.Fatal("published participant state for a retired admission")
			}
			requireLiveReplacement(t, rt, replacement)
		})
	}
}

func TestEffectClosePreservesReplacement(t *testing.T) {
	for _, tc := range []struct {
		name        string
		residual    bool
		reopenFirst bool
	}{
		{"complete-before-reopen", false, false},
		{"complete-after-reopen", false, true},
		{"residual-before-reopen", true, false},
		{"residual-after-reopen", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := lifetimePeer(t)
			var rt *urex.Runtime
			var old, replacement urex.Conn
			reopened, tailCalls, closedErrors := false, 0, 0
			mux := new(urex.ServeMux)
			mux.OnClose(func(_ context.Context, fd int32) {
				if reopened {
					return
				}
				reopened = true
				var err error
				replacement, err = rt.Connect("tcp4", peer.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
			})
			mux.OnError(func(_ context.Context, err error) {
				if !errors.Is(err, urex.ErrClosed) {
					t.Errorf("close tail error = %v, want ErrClosed", err)
				}
				closedErrors++
			})
			eff := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
				old = conn
				return kont.Bind(urex.PerformClose(conn), func(struct{}) kont.Eff[struct{}] {
					tailCalls++
					if tc.residual {
						return urex.PerformClose(conn)
					}
					return kont.Pure(struct{}{})
				})
			})
			handler := urex.CombineHandlers(eff, mux)
			if tc.reopenFirst {
				handler = urex.CombineHandlers(mux, eff)
			}
			rt = newLifetimeRuntime(t, handler)
			lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return reopened })
			if old != replacement || tailCalls != 1 {
				t.Fatalf("old=%d replacement=%d close tail calls=%d", old, replacement, tailCalls)
			}
			if closedErrors != map[bool]int{false: 0, true: 1}[tc.residual] {
				t.Fatalf("closed errors=%d", closedErrors)
			}
			requireLiveReplacement(t, rt, replacement)
		})
	}
}

func TestBufferedDispatchStopsAfterReuse(t *testing.T) {
	for _, mode := range []string{"boundary", "framer", "session"} {
		t.Run(mode, func(t *testing.T) {
			peer := lifetimePeer(t)
			var rt *urex.Runtime
			var replacement urex.Conn
			replaced, delivered := false, 0
			next := new(urex.ServeMux)
			next.OnData(func(_ context.Context, conn urex.Conn, _ []byte) {
				delivered++
				if !replaced {
					replacement = replaceLifetimeConn(t, rt, conn, peer)
					replaced = true
				}
			})
			wire := []byte("first\nsecond\n")
			var handler urex.Handler
			switch mode {
			case "boundary":
				handler = urex.MessageBoundaryMiddleware(urex.LineBoundary())(next)
			case "framer":
				wire = []byte{1, 'a', 1, 'b'}
				handler = urex.FramerMiddleware(framer.WithReadTCP())(next)
			case "session":
				handler = urex.SessionMiddleware(func(conn urex.Conn, _ *sess.Endpoint) kont.Eff[struct{}] {
					return kont.Bind(sess.SendThen(1, kont.Pure(struct{}{})), func(struct{}) kont.Eff[struct{}] {
						replacement = replaceLifetimeConn(t, rt, conn, peer)
						replaced = true
						return sess.CloseDone(struct{}{})
					})
				})(next)
			}
			rt = newLifetimeRuntime(t, handler)
			client := lifetimeClient(t, rt)
			if _, err := client.Write(wire); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return replaced })
			want := 1
			if mode == "session" {
				want = 0
			}
			if delivered != want {
				t.Fatalf("delivered=%d, want %d", delivered, want)
			}
			requireLiveReplacement(t, rt, replacement)
		})
	}
}

func TestProtocolGuardCleanupPreservesReplacement(t *testing.T) {
	for _, mode := range []string{"effect", "session"} {
		t.Run(mode, func(t *testing.T) {
			peer := lifetimePeer(t)
			var rt *urex.Runtime
			var replacement urex.Conn
			replaced := false
			mux := new(urex.ServeMux)
			mux.OnError(func(_ context.Context, err error) {
				var guard *urex.GuardViolation
				if !errors.As(err, &guard) {
					t.Errorf("unexpected error: %v", err)
					return
				}
				replacement = replaceLifetimeConn(t, rt, guard.Conn, peer)
				replaced = true
			})
			var protocol urex.Handler
			if mode == "effect" {
				protocol = urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
					return urex.RecvBind(conn, nil, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
				}, urex.WithEffGuardExpr(cove.ExprFalse[urex.ConnContext]()))
			} else {
				protocol = urex.NewSessionHandler(nil, func(urex.Conn, *sess.Endpoint, *urex.Runtime) kont.Eff[struct{}] {
					return sess.RecvBind(func(int) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
				}, urex.WithSessionGuardExpr(cove.ExprFalse[urex.ConnContext]()))
			}
			rt = newLifetimeRuntime(t, urex.CombineHandlers(protocol, mux))
			lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return replaced })
			requireLiveReplacement(t, rt, replacement)
		})
	}
}

func TestDataCallbacksPreserveReplacement(t *testing.T) {
	for _, mode := range []string{"boundary-parser", "dispatcher-code", "guard", "dispatch-guard",
		"guard-list", "guard-expressions", "same-prefix", "inherited-guard"} {
		t.Run(mode, func(t *testing.T) {
			peer := lifetimePeer(t)
			var rt *urex.Runtime
			var conn, replacement urex.Conn
			replaced, delivered := false, 0
			replace := func() {
				replacement = replaceLifetimeConn(t, rt, conn, peer)
				replaced = true
			}
			next := new(urex.ServeMux)
			next.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c })
			next.OnData(func(context.Context, urex.Conn, []byte) { delivered++ })
			next.OnError(func(_ context.Context, err error) {
				var guard *urex.GuardViolation
				if !errors.As(err, &guard) {
					t.Errorf("unexpected error: %v", err)
					return
				}
				replace()
			})
			var handler urex.Handler
			switch mode {
			case "boundary-parser":
				handler = urex.MessageBoundaryMiddleware(func(data []byte) int {
					replace()
					return len(data)
				})(next)
			case "dispatcher-code":
				tree := new(urex.HandlerTree)
				tree.Register(1, next)
				tree.Build()
				handler = urex.NewCodeDispatcher(tree, next, func([]byte) urex.EventCode {
					replace()
					return 1
				})
			case "guard", "dispatch-guard":
				contexts := urex.NewConnContextMap()
				guard := cove.ExprFalse[urex.ConnContext]()
				if mode == "guard" {
					handler = urex.GuardExprMiddleware(nil, contexts, urex.RequireConnExpr("deny", guard))(next)
				} else {
					tree := new(urex.HandlerTree)
					tree.Register(1, next)
					tree.UseGuard(1, 16, guard)
					tree.Build()
					handler = urex.NewGuardedCodeDispatcher(tree, next, func([]byte) urex.EventCode { return 1 }, contexts, nil)
				}
				handler = urex.WithConnContext(contexts)(handler)
			case "guard-list", "guard-expressions", "same-prefix", "inherited-guard":
				contexts := urex.NewConnContextMap()
				first := func(urex.ConnContext) bool {
					replace()
					return true
				}
				second := func(urex.ConnContext) bool {
					t.Error("next guard ran on a replacement connection")
					return true
				}
				switch mode {
				case "guard-list":
					handler = urex.GuardMiddleware(nil, contexts,
						urex.RequireConn("first", first), urex.RequireConn("second", second))(next)
				case "guard-expressions":
					handler = urex.GuardExprMiddleware(nil, contexts,
						urex.RequireConnExpr("first", cove.ExprAtom(first)),
						urex.RequireConnExpr("second", cove.ExprAtom(second)))(next)
				default:
					tree := new(urex.HandlerTree)
					tree.Register(1, next)
					depth := uint8(16)
					if mode == "inherited-guard" {
						depth = 0
					}
					tree.UseGuard(1, depth, cove.ExprAtom(first))
					tree.UseGuard(1, 16, cove.ExprAtom(second))
					tree.Build()
					handler = urex.NewGuardedCodeDispatcher(tree, next, func([]byte) urex.EventCode { return 1 }, contexts, nil)
				}
				handler = urex.WithConnContext(contexts)(handler)
			}
			rt = newLifetimeRuntime(t, handler)
			client := lifetimeClient(t, rt)
			if _, err := client.Write([]byte("payload")); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return replaced })
			if delivered != 0 {
				t.Fatalf("delivered %d stale data events", delivered)
			}
			requireLiveReplacement(t, rt, replacement)
		})
	}
}

func TestRawReadRange(t *testing.T) {
	for _, tc := range []struct {
		name  string
		slots int
	}{{"owned", 0}, {"pooled", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			var got []byte
			mux := new(urex.ServeMux)
			mux.OnData(func(_ context.Context, _ urex.Conn, b []byte) {
				if len(b) != cap(b) {
					t.Fatalf("callback length %d, capacity %d", len(b), cap(b))
				}
				got = append(got, b...)
			})
			opts := urex.DefaultRuntimeOptions()
			opts.MaxConnections = tc.slots
			opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18 }}
			rt, err := urex.NewRuntime(mux, opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := rt.Shutdown(); err != nil {
					t.Error(err)
				}
			})
			if err := rt.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			peer := lifetimeClient(t, rt)
			for _, payload := range []string{"A", "bc"} {
				got = got[:0]
				if n, err := peer.Write([]byte(payload)); err != nil || n != len(payload) {
					t.Fatal(n, err)
				}
				pollLifetimeUntil(t, rt, func() bool { return len(got) >= len(payload) })
				if string(got) != payload {
					t.Fatalf("read %q, want %q", got, payload)
				}
			}
		})
	}
}
