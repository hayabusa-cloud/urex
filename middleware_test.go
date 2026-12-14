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

func TestApplySingle(t *testing.T) {
	var called bool
	mw := urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
		return func(ctx context.Context, conn urex.Conn, data []byte) {
			called = true
			next.HandleData(ctx, conn, data)
		}
	})

	h := urex.Apply(urex.NoopHandler{}, mw)
	h.HandleData(context.Background(), 1, []byte("x"))
	if !called {
		t.Error("middleware was not called")
	}
}

func TestApplyOrder(t *testing.T) {
	var order []int
	makeMW := func(id int) urex.Middleware {
		return urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
			return func(ctx context.Context, conn urex.Conn, data []byte) {
				order = append(order, id)
				next.HandleData(ctx, conn, data)
			}
		})
	}

	h := urex.Apply(urex.NoopHandler{}, makeMW(1), makeMW(2), makeMW(3))
	h.HandleData(context.Background(), 1, nil)

	if len(order) != 3 {
		t.Fatalf("len(order) = %d, want 3", len(order))
	}
	if order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Errorf("order = %v, want [1, 2, 3]", order)
	}
}

func TestMiddlewareInputs(t *testing.T) {
	var calls string
	wrap := func(name string) urex.Middleware {
		return func(next urex.Handler) urex.Handler {
			calls += name
			return next
		}
	}
	layers := []urex.Middleware{wrap("a"), wrap("b"), nil}
	layers[2] = func(next urex.Handler) urex.Handler {
		calls += "c"
		layers[0], layers[1] = wrap("x"), wrap("y")
		return next
	}
	chain := urex.Chain(layers...)
	base := urex.NoopHandler{}
	urex.Apply(base, layers...)
	if calls != "cba" {
		t.Fatalf("Apply called %q, want cba", calls)
	}
	calls = ""
	layers[2] = wrap("z")
	chain(base)
	chain(base)
	if calls != "cbacba" {
		t.Fatalf("two installations called %q, want cbacba", calls)
	}
}

func TestChain(t *testing.T) {
	var order []int
	makeMW := func(id int) urex.Middleware {
		return urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
			return func(ctx context.Context, conn urex.Conn, data []byte) {
				order = append(order, id)
				next.HandleData(ctx, conn, data)
			}
		})
	}

	chain := urex.Chain(makeMW(1), makeMW(2))
	h := chain(urex.NoopHandler{})
	h.HandleData(context.Background(), 1, nil)

	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Errorf("order = %v, want [1, 2]", order)
	}
}

func TestMiddlewarePassthrough(t *testing.T) {
	// DataMiddleware should pass other events through to next unchanged.
	var acceptCalled bool
	mw := urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
		return func(ctx context.Context, conn urex.Conn, data []byte) {
			next.HandleData(ctx, conn, data)
		}
	})

	inner := &testHandler{calls: map[string]int{}}
	h := urex.Apply(inner, mw)
	h.HandleAccept(context.Background(), 1, 2)
	_ = acceptCalled

	if inner.calls["accept"] != 1 {
		t.Error("non-intercepted event should pass through")
	}
}

func TestMiddlewareLeft(t *testing.T) {
	var order []int
	a := urex.Middleware(func(next urex.Handler) urex.Handler {
		order = append(order, 1)
		return next
	})
	b := urex.Middleware(func(next urex.Handler) urex.Handler {
		order = append(order, 2)
		return next
	})
	composed := a.Left(b)
	composed(urex.NoopHandler{})
	// a.Left(b)(h) = a(b(h)), so b runs first (inner), then a (outer)
	if len(order) != 2 || order[0] != 2 || order[1] != 1 {
		t.Errorf("Left order = %v, want [2 1]", order)
	}
}

func TestMiddlewareRight(t *testing.T) {
	var order []int
	a := urex.Middleware(func(next urex.Handler) urex.Handler {
		order = append(order, 1)
		return next
	})
	b := urex.Middleware(func(next urex.Handler) urex.Handler {
		order = append(order, 2)
		return next
	})
	composed := a.Right(b)
	composed(urex.NoopHandler{})
	// a.Right(b)(h) = b(a(h)), so a runs first (inner), then b (outer)
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Errorf("Right order = %v, want [1 2]", order)
	}
}

func TestMiddlewareIdentityIsNeutral(t *testing.T) {
	called := false
	m := urex.Middleware(func(next urex.Handler) urex.Handler {
		called = true
		return next
	})
	// MiddlewareIdentity.Left(m) should behave like m.
	composed := urex.MiddlewareIdentity.Left(m)
	composed(urex.NoopHandler{})
	if !called {
		t.Error("MiddlewareIdentity.Left(m) should invoke m")
	}
}

func TestEventSpecificMiddlewareInterceptors(t *testing.T) {
	var order []string
	inner := newAllEventRecorder(true)
	h := urex.Apply(inner,
		urex.AcceptMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, urex.Listener) {
			return func(ctx context.Context, conn urex.Conn, listener urex.Listener) {
				order = append(order, "accept")
				next.HandleAccept(ctx, conn, listener)
			}
		}),
		urex.ConnectMiddleware(func(next urex.Handler) func(context.Context, urex.Conn) {
			return func(ctx context.Context, conn urex.Conn) {
				order = append(order, "connect")
				next.HandleConnect(ctx, conn)
			}
		}),
		urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
			return func(ctx context.Context, conn urex.Conn, data []byte) {
				order = append(order, "data")
				next.HandleData(ctx, conn, data)
			}
		}),
		urex.WrittenMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, int) {
			return func(ctx context.Context, conn urex.Conn, n int) {
				order = append(order, "written")
				next.HandleWritten(ctx, conn, n)
			}
		}),
		urex.DisconnectMiddleware(func(next urex.Handler) func(context.Context, urex.Conn) {
			return func(ctx context.Context, conn urex.Conn) {
				order = append(order, "disconnect")
				next.HandleDisconnect(ctx, conn)
			}
		}),
		urex.CloseMiddleware(func(next urex.Handler) func(context.Context, int32) {
			return func(ctx context.Context, fd int32) {
				order = append(order, "close")
				next.HandleClose(ctx, fd)
			}
		}),
		urex.ListenMiddleware(func(next urex.Handler) func(context.Context, urex.Listener) {
			return func(ctx context.Context, listener urex.Listener) {
				order = append(order, "listen")
				next.HandleListen(ctx, listener)
			}
		}),
		urex.TickedMiddleware(func(next urex.Handler) func(context.Context, int, time.Time) bool {
			return func(ctx context.Context, id int, at time.Time) bool {
				order = append(order, "ticked")
				return next.HandleTicked(ctx, id, at)
			}
		}),
		urex.ErrorMiddleware(func(next urex.Handler) func(context.Context, error) {
			return func(ctx context.Context, err error) {
				order = append(order, "error")
				next.HandleError(ctx, err)
			}
		}),
		urex.StopMiddleware(func(next urex.Handler) func(context.Context) {
			return func(ctx context.Context) {
				order = append(order, "stop")
				next.HandleStop(ctx)
			}
		}),
	)

	ctx := context.Background()
	at := time.Unix(10, 20)
	errSentinel := context.Canceled

	h.HandleAccept(ctx, 1, 2)
	h.HandleConnect(ctx, 3)
	h.HandleData(ctx, 4, []byte("payload"))
	h.HandleWritten(ctx, 5, 6)
	h.HandleDisconnect(ctx, 7)
	h.HandleClose(ctx, 8)
	h.HandleListen(ctx, 9)
	if !h.HandleTicked(ctx, 10, at) {
		t.Fatal("HandleTicked = false, want downstream true")
	}
	h.HandleError(ctx, errSentinel)
	h.HandleStop(ctx)

	wantOrder := []string{"accept", "connect", "data", "written", "disconnect", "close", "listen", "ticked", "error", "stop"}
	if len(order) != len(wantOrder) {
		t.Fatalf("order length = %d, want %d: %v", len(order), len(wantOrder), order)
	}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Fatalf("order[%d] = %q, want %q; order=%v", i, order[i], wantOrder[i], order)
		}
	}
	if inner.accept != 1 || inner.acceptListener != 2 {
		t.Fatalf("accept = (%d,%d), want (1,2)", inner.accept, inner.acceptListener)
	}
	if inner.connect != 3 {
		t.Fatalf("connect = %d, want 3", inner.connect)
	}
	if string(inner.data) != "payload" {
		t.Fatalf("data = %q, want payload", inner.data)
	}
	if inner.writtenConn != 5 || inner.writtenN != 6 {
		t.Fatalf("written = (%d,%d), want (5,6)", inner.writtenConn, inner.writtenN)
	}
	if inner.disconnect != 7 {
		t.Fatalf("disconnect = %d, want 7", inner.disconnect)
	}
	if inner.closeFD != 8 {
		t.Fatalf("close = %d, want 8", inner.closeFD)
	}
	if inner.listen != 9 {
		t.Fatalf("listen = %d, want 9", inner.listen)
	}
	if inner.tickID != 10 || !inner.tickAt.Equal(at) {
		t.Fatalf("tick = (%d,%v), want (10,%v)", inner.tickID, inner.tickAt, at)
	}
	if inner.err != errSentinel {
		t.Fatalf("error = %v, want %v", inner.err, errSentinel)
	}
	if inner.stops != 1 {
		t.Fatalf("stops = %d, want 1", inner.stops)
	}
}
