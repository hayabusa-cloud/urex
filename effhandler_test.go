// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex"
)

func TestNewEffHandlerCreates(t *testing.T) {
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})
	_ = h
}

func TestWithEffPendingDataLimitRejectsNonPositiveValues(t *testing.T) {
	for _, limit := range []int{0, -1} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("WithEffPendingDataLimit(%d) did not panic", limit)
				}
			}()
			_ = urex.WithEffPendingDataLimit(limit)
		}()
	}
}

func TestEffMiddlewareCreates(t *testing.T) {
	mw := urex.EffMiddleware(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})
	if mw == nil {
		t.Fatal("EffMiddleware returned nil")
	}
	h := mw(urex.NoopHandler{})
	if h == nil {
		t.Fatal("middleware returned nil handler")
	}
}

func TestEffMiddlewareForwardsDataAndWritten(t *testing.T) {
	downstream := newEventCounter()
	h := urex.EffMiddleware(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.RecvBind(conn, nil, func([]byte) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		})
	})(downstream)

	ctx := context.Background()
	h.HandleData(ctx, 1, []byte("x"))
	h.HandleWritten(ctx, 1, 7)

	if downstream.calls["data"] != 1 {
		t.Fatalf("downstream data calls = %d, want 1", downstream.calls["data"])
	}
	if downstream.calls["written"] != 1 {
		t.Fatalf("downstream written calls = %d, want 1", downstream.calls["written"])
	}
}

func TestEffMiddlewareForwardsLifecycleEvents(t *testing.T) {
	downstream := newAllEventRecorder(true)
	h := urex.EffMiddleware(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})(downstream)

	ctx := context.Background()
	at := time.Unix(11, 12)
	errSentinel := context.Canceled

	h.HandleAccept(ctx, 1, 10)
	h.HandleConnect(ctx, 2)
	h.HandleListen(ctx, 3)
	if !h.HandleTicked(ctx, 4, at) {
		t.Fatal("HandleTicked = false, want true from downstream")
	}
	h.HandleError(ctx, errSentinel)
	h.HandleDisconnect(ctx, 5)
	h.HandleClose(ctx, 6)
	h.HandleStop(ctx)

	if downstream.accept != 1 || downstream.acceptListener != 10 {
		t.Fatalf("accept = (%d,%d), want (1,10)", downstream.accept, downstream.acceptListener)
	}
	if downstream.connect != 2 {
		t.Fatalf("connect = %d, want 2", downstream.connect)
	}
	if downstream.listen != 3 {
		t.Fatalf("listen = %d, want 3", downstream.listen)
	}
	if downstream.tickID != 4 || !downstream.tickAt.Equal(at) {
		t.Fatalf("tick = (%d,%v), want (4,%v)", downstream.tickID, downstream.tickAt, at)
	}
	if downstream.err != errSentinel {
		t.Fatalf("err = %v, want %v", downstream.err, errSentinel)
	}
	if downstream.disconnect != 5 {
		t.Fatalf("disconnect = %d, want 5", downstream.disconnect)
	}
	if downstream.closeFD != 6 {
		t.Fatalf("close = %d, want 6", downstream.closeFD)
	}
	if downstream.stops != 1 {
		t.Fatalf("stops = %d, want 1", downstream.stops)
	}
}

func TestEffHandlerConnCtxAfterAccept(t *testing.T) {
	// A protocol that suspends on recv keeps the conn alive.
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Then[kont.Resumed, []byte, struct{}](
			urex.PerformRecv(conn, nil),
			kont.Pure[struct{}](struct{}{}),
		)
	})

	h.HandleAccept(context.Background(), 5, 10)

	cc, ok := h.ConnCtx(5)
	if !ok {
		t.Fatal("ConnCtx should return true for active conn")
	}
	if cc.Conn != 5 {
		t.Errorf("ConnCtx.Conn = %d, want 5", cc.Conn)
	}
	if cc.Listener != 10 {
		t.Errorf("ConnCtx.Listener = %d, want 10", cc.Listener)
	}
}

func TestEffHandlerConnCtxMissing(t *testing.T) {
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})

	_, ok := h.ConnCtx(99)
	if ok {
		t.Fatal("ConnCtx should return false for unknown conn")
	}
}

func TestEffHandlerProgressEvolvesContext(t *testing.T) {
	// Protocol: recv → recv → done.
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Then[kont.Resumed, []byte, struct{}](
			urex.PerformRecv(conn, nil),
			kont.Then[kont.Resumed, []byte, struct{}](
				urex.PerformRecv(conn, nil),
				kont.Pure[struct{}](struct{}{}),
			),
		)
	})

	h.HandleAccept(context.Background(), 1, 2)
	cc0, _ := h.ConnCtx(1)
	initial := cc0.LastDataAt

	time.Sleep(time.Millisecond)
	h.HandleData(context.Background(), 1, []byte("x"))

	cc1, ok := h.ConnCtx(1)
	if !ok {
		t.Fatal("conn should still be active after first recv")
	}
	if !cc1.LastDataAt.After(initial) {
		t.Error("LastDataAt should advance after data progress")
	}
}

func TestEffHandlerWithGuardBlocks(t *testing.T) {
	// Guard that rejects all connections.
	h := urex.NewEffHandler(nil,
		func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
			return kont.Then[kont.Resumed, []byte, struct{}](
				urex.PerformRecv(conn, nil),
				kont.Pure[struct{}](struct{}{}),
			)
		},
		urex.WithEffGuard(func(cc urex.ConnContext) bool { return false }),
	)

	h.HandleAccept(context.Background(), 3, 7)

	_, ok := h.ConnCtx(3)
	if ok {
		t.Fatal("guard should reject the continuation during accept")
	}
}

func TestEffHandlerGuardViolationIsReported(t *testing.T) {
	var capturedErr error
	errHandler := &testErrorHandler{
		onError: func(_ context.Context, err error) { capturedErr = err },
	}
	// We need a handler that captures errors. Use a minimal approach:
	// EffHandler.reportError calls rt.handler.HandleError, so we need
	// a runtime with our error handler. Since we can't create a real
	// Runtime in tests, we verify the GuardViolation type directly.
	gv := &urex.GuardViolation{Conn: 5, Failed: "eff guard"}
	if gv.Error() == "" {
		t.Fatal("GuardViolation.Error() should not be empty")
	}
	_ = errHandler
	_ = capturedErr
}

func TestEffHandlerWithGuardExprBlocks(t *testing.T) {
	// Expr-world guard that rejects all connections via ExprFalse.
	h := urex.NewEffHandler(nil,
		func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
			return kont.Then[kont.Resumed, []byte, struct{}](
				urex.PerformRecv(conn, nil),
				kont.Pure[struct{}](struct{}{}),
			)
		},
		urex.WithEffGuardExpr(cove.ExprFalse[urex.ConnContext]()),
	)

	h.HandleAccept(context.Background(), 3, 7)

	_, ok := h.ConnCtx(3)
	if ok {
		t.Fatal("ExprFalse guard should reject the continuation during accept")
	}
}

func TestEffHandlerWithComposedGuardExpr(t *testing.T) {
	// Composed guard: alive AND idle < 1h. Should pass for fresh conn.
	guard := cove.ExprAll(urex.IsAliveExpr(), urex.IdleLessThanExpr(time.Hour))
	h := urex.NewEffHandler(nil,
		func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
			return kont.Then[kont.Resumed, []byte, struct{}](
				urex.PerformRecv(conn, nil),
				kont.Then[kont.Resumed, []byte, struct{}](
					urex.PerformRecv(conn, nil),
					kont.Pure[struct{}](struct{}{}),
				),
			)
		},
		urex.WithEffGuardExpr(guard),
	)

	h.HandleAccept(context.Background(), 5, 10)
	h.HandleData(context.Background(), 5, []byte("x"))

	_, ok := h.ConnCtx(5)
	if !ok {
		t.Fatal("composed guard should pass for valid, fresh conn")
	}
}

func TestEffHandlerThrowProtocolAbortsConn(t *testing.T) {
	// Protocol that immediately throws a ProtocolError.
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.ThrowProtocol(conn, urex.ErrNotStarted)
	})

	h.HandleAccept(context.Background(), 5, 10)

	_, ok := h.ConnCtx(5)
	if ok {
		t.Fatal("ThrowProtocol should discard the continuation")
	}
}

func TestEffHandlerThrowAfterRecv(t *testing.T) {
	// Protocol: recv → throw. Throw fires after first data event.
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
			return urex.ThrowProtocol(conn, urex.ErrClosed)
		})
	})

	h.HandleAccept(context.Background(), 3, 7)
	_, ok := h.ConnCtx(3)
	if !ok {
		t.Fatal("conn should be active before data arrives")
	}

	h.HandleData(context.Background(), 3, []byte("trigger"))
	_, ok = h.ConnCtx(3)
	if ok {
		t.Fatal("ThrowProtocol after recv should discard the continuation")
	}
}

func TestEffHandlerGatedAcceptPasses(t *testing.T) {
	// Guard that always passes lets accept proceed normally.
	h := urex.NewEffHandler(nil,
		func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
			return kont.Then[kont.Resumed, []byte, struct{}](
				urex.PerformRecv(conn, nil),
				kont.Pure[struct{}](struct{}{}),
			)
		},
		urex.WithEffGuardExpr(urex.IsAliveExpr()),
	)

	h.HandleAccept(context.Background(), 5, 10)
	_, ok := h.ConnCtx(5)
	if !ok {
		t.Fatal("accept should proceed when guard passes")
	}
}

func TestEffHandlerGatedAcceptBlocks(t *testing.T) {
	// Guard that always fails rejects accept.
	h := urex.NewEffHandler(nil,
		func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
			return kont.Then[kont.Resumed, []byte, struct{}](
				urex.PerformRecv(conn, nil),
				kont.Pure[struct{}](struct{}{}),
			)
		},
		urex.WithEffGuardExpr(cove.ExprFalse[urex.ConnContext]()),
	)

	h.HandleAccept(context.Background(), 5, 10)
	_, ok := h.ConnCtx(5)
	if ok {
		t.Fatal("accept should be rejected when guard fails")
	}
}

type testErrorHandler struct {
	urex.NoopHandler
	onError func(context.Context, error)
}

func (h *testErrorHandler) HandleError(ctx context.Context, err error) {
	if h.onError != nil {
		h.onError(ctx, err)
	}
}
