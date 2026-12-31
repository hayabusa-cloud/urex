// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"testing"

	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/uring"
)

func TestRuntimeColdAccessorsAndEarlyErrors(t *testing.T) {
	ring := &uring.Uring{}
	rt := withTestSendStorage(&Runtime{
		ring:         ring,
		connBufs:     make(map[Conn][]byte),
		closing:      make(map[Conn]struct{}),
		pendingConns: make(map[Conn]struct{}),
		sends:        make(map[Conn]*connSendState),
	})

	if rt.Ring() != ring {
		t.Fatal("Ring should return the runtime-owned ring pointer")
	}
	if rt.runtimeContext() != context.Background() {
		t.Fatal("runtimeContext should default to context.Background")
	}
	if err := rt.Poll(); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("Poll before Start err = %v, want %v", err, ErrNotStarted)
	}
	if err := rt.Send(1, nil); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("Send empty err = %v, want %v", err, ErrInvalidParam)
	}
	if err := rt.Send(1, []byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send unknown conn err = %v, want %v", err, ErrClosed)
	}

	rt.connBufs[1] = nil
	rt.pendingConns[1] = struct{}{}
	if err := rt.Send(1, []byte("x")); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Send pending conn err = %v, want %v", err, ErrNotConnected)
	}

	ctx := context.WithValue(context.Background(), struct{}{}, "ctx")
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if rt.runtimeContext() != rt.ctx {
		t.Fatal("runtimeContext should return the bound runtime context")
	}

	stopped := &Runtime{stopped: true}
	if err := stopped.Start(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Start after Stop err = %v, want %v", err, ErrClosed)
	}
	if err := stopped.Send(1, []byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send after Stop err = %v, want %v", err, ErrClosed)
	}
}

func TestRuntimeBindColdHelpers(t *testing.T) {
	closeConn(context.Background(), nil, 1)

	if !connDispatchContinues(nil, 1, nil) {
		t.Fatal("nil runtime dispatch should continue")
	}
	if connDispatchContinues(&Runtime{stopped: true}, 1, nil) {
		t.Fatal("stopped runtime without live connection dispatch should stop")
	}
	stopped := withTestSendStorage(&Runtime{
		stopped:  true,
		connBufs: map[Conn][]byte{1: nil},
	})
	if !connDispatchContinues(stopped, 1, connAdmission(stopped, 1)) {
		t.Fatal("stopped runtime with live connection dispatch should continue")
	}
	if connDispatchContinues(&Runtime{
		closing: map[Conn]struct{}{1: {}},
	}, 1, nil) {
		t.Fatal("closing connection dispatch should stop")
	}
	open := withTestSendStorage(&Runtime{
		connBufs: map[Conn][]byte{1: nil},
	})
	admission := connAdmission(open, 1)
	if !connDispatchContinues(open, 1, admission) {
		t.Fatal("open connection dispatch should continue")
	}
	open.sends[1] = newConnSendState(1, 1)
	if connDispatchContinues(open, 1, admission) {
		t.Fatal("replacement admission must not continue an old event")
	}
	if connDispatchContinues(withTestSendStorage(&Runtime{
		connBufs: map[Conn][]byte{},
	}), 1, nil) {
		t.Fatal("unknown connection dispatch should stop")
	}
}

type runtimeGuardColdRecorder struct {
	NoopHandler
	accepts int
	data    int
	errors  []error
}

func (h *runtimeGuardColdRecorder) HandleAccept(context.Context, Conn, Listener) {
	h.accepts++
}

func (h *runtimeGuardColdRecorder) HandleData(context.Context, Conn, []byte) {
	h.data++
}

func (h *runtimeGuardColdRecorder) HandleError(_ context.Context, err error) {
	h.errors = append(h.errors, err)
}

func TestRuntimeStopAlreadyStoppedIsNoop(t *testing.T) {
	rt := &Runtime{stopped: true, stopComplete: true}

	rt.Stop()

	if !rt.stopped || !rt.stopComplete {
		t.Fatal("Stop on a completed runtime should preserve terminal state")
	}
}

func TestCloseConnBoundRuntimeUnknownConnIsIdempotent(t *testing.T) {
	rec := &runtimeGuardColdRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		closing:  make(map[Conn]struct{}),
		connBufs: make(map[Conn][]byte),
	})

	closeConn(context.Background(), rt, 123)

	if len(rec.errors) != 0 {
		t.Fatalf("errors = %v, want none for idempotent unknown close", rec.errors)
	}
}

func TestGuardMiddlewareExpressionBoundRuntimeRejectsAndReports(t *testing.T) {
	const conn = Conn(124)
	ctxMap := NewConnContextMap()
	ctxMap.entries[conn] = &ConnContext{Conn: conn, Listener: 7}

	rec := &runtimeGuardColdRecorder{}
	handler := GuardMiddleware(
		nil,
		ctxMap,
		RequireConnExpr("never", expr.False[ConnContext]()),
	)(rec)
	rt := newDispatchRuntimeForTest(handler, conn)
	var closed Conn
	rt.closeStarter = func(c Conn) error {
		closed = c
		return nil
	}
	handler.HandleData(t.Context(), conn, []byte("blocked"))
	if closed != conn {
		t.Fatalf("closed %d, want %d after guard rejection", closed, conn)
	}
	// Retained metadata alone cannot authorize another guard evaluation.
	handler.HandleData(t.Context(), conn, []byte("late"))

	if rec.data != 0 {
		t.Fatalf("data calls = %d, want 0 after guard rejection", rec.data)
	}
	if len(rec.errors) != 1 {
		t.Fatalf("errors = %v, want guard violation", rec.errors)
	}
	if _, ok := rec.errors[0].(*GuardViolation); !ok {
		t.Fatalf("first error = %T %v, want *GuardViolation", rec.errors[0], rec.errors[0])
	}
}
