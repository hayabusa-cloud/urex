// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

// suppressMiddlewareRetirement leaves state cleanup to Runtime's graph-owned
// finalizers while preventing both optional retirement notifications.
func suppressMiddlewareRetirement(h urex.Handler) urex.Handler {
	return urex.Apply(h,
		urex.DisconnectMiddleware(func(urex.Handler) func(context.Context, urex.Conn) {
			return func(context.Context, urex.Conn) {}
		}),
		urex.CloseMiddleware(func(urex.Handler) func(context.Context, int32) {
			return func(context.Context, int32) {}
		}),
	)
}

func TestMaxConnectionsRetiresWithoutNotifications(t *testing.T) {
	accepted := 0
	app := new(urex.ServeMux)
	app.OnConnect(func(context.Context, urex.Conn) { accepted++ })
	h := suppressMiddlewareRetirement(urex.MaxConnectionsMiddleware(1, nil)(app))
	var second urex.Conn
	secondClosed := false
	events := new(urex.ServeMux)
	events.OnClose(func(_ context.Context, fd int32) {
		secondClosed = secondClosed || urex.Conn(fd) == second
	})
	rt := newLifetimeRuntime(t, urex.CombineHandlers(events, h))
	peer := lifetimePeer(t)
	first, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return accepted == 1 })
	// Allocate a distinct descriptor before retiring the first admission, so
	// a stale membership cannot masquerade as the same connection.
	second, err = rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("simultaneously owned connections share a descriptor")
	}
	if err := rt.Close(first); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return accepted == 2 || secondClosed })
	if accepted != 2 || secondClosed {
		t.Fatalf("closing connection retained admission: accepted=%d secondClosed=%v", accepted, secondClosed)
	}
}

func TestTrackingRetiresWithoutNotificationsPreservingBorrow(t *testing.T) {
	tracking, participants := urex.ConnectionTrackingMiddleware(func(urex.Conn) string { return "borrowed state" })
	var rt *urex.Runtime
	called := false
	app := new(urex.ServeMux)
	app.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) {
		called = true
		participant, ok := participants.Get(conn)
		if !ok {
			t.Fatal("accepted participant missing")
		}
		if err := rt.Close(conn); err != nil {
			t.Fatal(err)
		}
		if _, ok := participants.Get(conn); ok {
			t.Error("closing participant remains in the collection")
		}
		if got := participant.Userdata(); got != "borrowed state" {
			t.Fatalf("active callback borrow changed: %q", got)
		}
	})
	rt = newLifetimeRuntime(t, suppressMiddlewareRetirement(tracking(app)))
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return called })
	if got := participants.Len(); got != 0 {
		t.Fatalf("retired participant count = %d, want 0", got)
	}
}

func TestIdleTimeoutRetiresWithoutNotifications(t *testing.T) {
	forwardConnect := true
	// The second admission is outside this idle policy. Its reused descriptor
	// must not inherit the first admission's timestamp.
	h := urex.Apply(urex.NoopHandler{},
		urex.ConnectMiddleware(func(next urex.Handler) func(context.Context, urex.Conn) {
			return func(ctx context.Context, conn urex.Conn) {
				if forwardConnect {
					next.HandleConnect(ctx, conn)
				}
			}
		}),
		urex.IdleTimeoutMiddleware(time.Nanosecond, nil),
	)
	connected, closed, ticks := 0, 0, 0
	events := new(urex.ServeMux)
	events.OnConnect(func(context.Context, urex.Conn) { connected++ })
	events.OnClose(func(context.Context, int32) { closed++ })
	events.OnTicked(func(context.Context, int, time.Time) bool {
		ticks++
		return false
	})
	rt := newLifetimeRuntime(t, urex.CombineHandlers(events, suppressMiddlewareRetirement(h)))
	peer := lifetimePeer(t)
	first, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return connected == 1 })
	forwardConnect = false
	if err := rt.Close(first); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return closed == 1 })
	replacement, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if replacement != first {
		t.Fatalf("fixture did not reuse descriptor: old=%d replacement=%d", first, replacement)
	}
	if _, err := rt.RegisterTimer(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return ticks != 0 })
	requireLiveReplacement(t, rt, replacement)
	if closed != 1 {
		t.Fatalf("old idle policy closed a replacement: close events=%d", closed)
	}
}

func TestMiddlewareFinalizationDoesNotAllocate(t *testing.T) {
	const runs = 1000
	for _, kind := range []string{"limit", "idle", "tracking"} {
		t.Run(kind, func(t *testing.T) {
			var mw urex.Middleware
			switch kind {
			case "limit":
				mw = urex.MaxConnectionsMiddleware(runs+1, nil)
			case "idle":
				mw = urex.IdleTimeoutMiddleware(time.Second, nil)
			case "tracking":
				mw, _ = urex.ConnectionTrackingMiddleware(func(conn urex.Conn) int { return int(conn) })
			}
			h := mw(urex.NoopHandler{})
			ctx := context.Background()
			// Prepare distinct occupied entries, including AllocsPerRun's warm-up.
			// Admission and state construction are outside this cleanup measure.
			for i := range runs + 1 {
				h.HandleAccept(ctx, urex.Conn(i), 0)
			}
			finalizer, ok := h.(urex.ConnFinalizer)
			if !ok {
				t.Fatal("middleware does not participate in runtime finalization")
			}
			conn := urex.Conn(0)
			allocs := testing.AllocsPerRun(runs, func() {
				finalizer.FinalizeConn(conn)
				finalizer.FinalizeConn(conn) // An absent entry is also harmless.
				conn++
			})
			if allocs != 0 {
				t.Fatalf("finalization allocations = %g, want 0", allocs)
			}
		})
	}
}
