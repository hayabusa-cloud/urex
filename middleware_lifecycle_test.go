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
	events.OnDisconnect(func(ctx context.Context, conn urex.Conn) {
		// A buffered connect must not reclaim the slot just returned.
		h.HandleConnect(ctx, conn)
	})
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
	if accepted != 1 {
		t.Fatal("forwarded a connect during disconnect")
	}
	pollLifetimeUntil(t, rt, func() bool { return accepted == 2 || secondClosed })
	if accepted != 2 || secondClosed {
		t.Fatalf("closing connection retained admission: accepted=%d secondClosed=%v", accepted, secondClosed)
	}
}

func TestTrackingInitializesOnceAcrossPaths(t *testing.T) {
	var rt *urex.Runtime
	var starts, calls int
	track, ps := urex.ConnectionTrackingMiddleware(func(c urex.Conn) int {
		starts++
		if starts > 1 {
			if err := rt.Close(c); err != nil {
				t.Fatal(err)
			}
		}
		return starts
	})
	var participant *urex.Participant[int]
	app := new(urex.ServeMux)
	app.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
		calls++
		p, ok := ps.Get(c)
		if !ok || p.Userdata() != 1 || (participant != nil && p != participant) {
			t.Fatal("accept paths did not share the original participant")
		}
		participant = p
	})
	root := urex.CombineHandlers(track(app), track(app))
	rt = newLifetimeRuntime(t, suppressMiddlewareRetirement(root))
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return starts != 0 })
	if starts != 1 || calls != 2 || participant == nil {
		t.Fatalf("starts=%d calls=%d participant=%v", starts, calls, participant)
	}
	if err := rt.Close(participant.Conn()); err != nil {
		t.Fatal(err)
	}
	if ps.Len() != 0 {
		t.Fatal("shared participant survived close")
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

func TestTrackingClosePreservesReplacement(t *testing.T) {
	peer := lifetimePeer(t)
	tracking, participants := urex.ConnectionTrackingMiddleware(func(urex.Conn) string { return "original" })
	mux := new(urex.ServeMux)
	rt := newLifetimeRuntime(t, mux)
	var replacement *urex.Participant[string]
	mux.OnClose(func(_ context.Context, fd int32) {
		if replacement != nil {
			return
		}
		// The descriptor is free before the first close observer runs.
		if _, ok := participants.Get(urex.Conn(fd)); ok {
			t.Fatal("original participant survived retirement")
		}
		conn, err := rt.Connect("tcp4", peer.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if conn != urex.Conn(fd) {
			t.Fatalf("fixture did not reuse descriptor %d, got %d", fd, conn)
		}
		replacement = participants.Add(conn, "replacement")
	})
	app := new(urex.ServeMux)
	app.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) {
		if err := rt.Close(conn); err != nil {
			t.Fatal(err)
		}
	})
	closes := 0
	app.OnClose(func(context.Context, int32) { closes++ })
	mux.Handle(tracking(app))
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return replacement != nil })
	conn := replacement.Conn()
	if got, ok := participants.Get(conn); !ok || got != replacement || closes != 1 {
		t.Fatalf("participant=%p, want %p after one forwarded close, got %d closes", got, replacement, closes)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	if participants.Len() != 0 {
		t.Fatal("the replacement's own close did not retire its participant")
	}
}

func TestMiddlewareInputAfterPolicyStop(t *testing.T) {
	p, err := urex.NewPolicy(urex.PolicyOptions[int]{
		Residents: 1, Inbound: 1,
		Rules: []urex.PolicyRule[int]{{At: urex.SendFrontier, Check: func(urex.PolicyView[int]) bool { return false }}},
	})
	if err != nil {
		t.Fatal(err)
	}
	frames, lines := new(urex.CountingHandler), new(urex.CountingHandler)
	contexts := urex.NewConnContextMap()
	tree := new(urex.HandlerTree)
	tree.Build()
	var checks, codes int
	mux := new(urex.ServeMux)
	var conn urex.Conn
	mux.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c })
	handlers := []urex.Handler{
		urex.FramerMiddleware()(frames),
		urex.MessageBoundaryMiddleware(urex.LineBoundary())(lines),
		urex.WithConnContext(contexts)(urex.NoopHandler{}),
		urex.GuardMiddleware(nil, contexts, urex.RequireConn("live", func(urex.ConnContext) bool {
			checks++
			return true
		}))(urex.NoopHandler{}),
		urex.NewCodeDispatcher(tree, urex.NoopHandler{}, func([]byte) urex.EventCode {
			codes++
			return 1
		}),
	}
	for _, h := range handlers {
		mux.HandleAny(h)
	}
	var notified bool
	mux.OnError(func(ctx context.Context, cause error) {
		if cause != urex.ErrPolicyGuard {
			t.Errorf("unexpected error %v", cause)
			return
		}
		notified = true
		cc := contexts.Lookup(conn)
		before := cc.LastDataAt
		// A wrapper flushes a suffix that would complete both messages.
		for _, h := range handlers {
			h.HandleData(ctx, conn, []byte{'\n'})
		}
		if cc.LastDataAt != before {
			t.Error("recorded activity after policy stop")
		}
	})
	rt := policyRuntime(t, p, mux, true)
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return frames.Accepted != 0 })
	checkInput := func(phase string) {
		t.Helper()
		if frames.Received != 1 || lines.Received != 2 || checks != 1 || codes != 1 {
			t.Fatalf("%s: frames=%d lines=%d checks=%d codes=%d", phase, frames.Received, lines.Received, checks, codes)
		}
	}
	// One complete frame and line, followed by a partial message in each.
	mux.HandleData(t.Context(), conn, []byte{1, '\n', 1})
	checkInput("live input")
	if err := rt.Send(conn, []byte("send")); err != urex.ErrPolicyGuard || !notified {
		t.Fatalf("send=%v notified=%v", err, notified)
	}
	checkInput("after stop")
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
	events.OnDisconnect(func(ctx context.Context, conn urex.Conn) {
		// Buffered callbacks must not recreate the finalized idle timestamp.
		h.HandleConnect(ctx, conn)
		h.HandleData(ctx, conn, []byte("pending"))
		h.HandleWritten(ctx, conn, 1)
	})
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
	if err := rt.Close(first); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return closed == 1 })
	forwardConnect = false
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
