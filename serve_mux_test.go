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

func TestServeMuxZeroValue(t *testing.T) {
	var m urex.ServeMux
	ctx := context.Background()

	// All methods should be safe on zero value.
	m.HandleAccept(ctx, 1, 2)
	m.HandleConnect(ctx, 1)
	m.HandleData(ctx, 1, nil)
	m.HandleWritten(ctx, 1, 0)
	m.HandleDisconnect(ctx, 1)
	m.HandleClose(ctx, 1)
	m.HandleListen(ctx, 1)
	m.HandleError(ctx, nil)
	m.HandleStop(ctx)
	m.HandleTicked(ctx, 0, time.Now())
}

func TestServeMuxOnAccept(t *testing.T) {
	var m urex.ServeMux
	var got urex.Conn
	m.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) {
		got = conn
	})
	m.HandleAccept(context.Background(), 42, 1)
	if got != 42 {
		t.Errorf("OnAccept conn = %d, want 42", got)
	}
}

func TestServeMuxOnData(t *testing.T) {
	var m urex.ServeMux
	var got []byte
	m.OnData(func(_ context.Context, _ urex.Conn, data []byte) {
		got = data
	})
	m.HandleData(context.Background(), 1, []byte("hello"))
	if string(got) != "hello" {
		t.Errorf("OnData data = %q, want %q", got, "hello")
	}
}

func TestServeMuxMultipleHandlers(t *testing.T) {
	var m urex.ServeMux
	count := 0
	m.OnAccept(func(context.Context, urex.Conn, urex.Listener) { count++ })
	m.OnAccept(func(context.Context, urex.Conn, urex.Listener) { count++ })
	m.OnAccept(func(context.Context, urex.Conn, urex.Listener) { count++ })
	m.HandleAccept(context.Background(), 1, 2)
	if count != 3 {
		t.Errorf("count = %d, want 3", count)
	}
}

func TestServeMuxTickedANDCombines(t *testing.T) {
	var m urex.ServeMux
	m.OnTicked(func(context.Context, int, time.Time) bool { return true })
	m.OnTicked(func(context.Context, int, time.Time) bool { return false })
	m.OnTicked(func(context.Context, int, time.Time) bool { return true })

	if m.HandleTicked(context.Background(), 0, time.Now()) {
		t.Error("HandleTicked should return false when any handler returns false")
	}
}

func TestServeMuxTickedAllTrue(t *testing.T) {
	var m urex.ServeMux
	m.OnTicked(func(context.Context, int, time.Time) bool { return true })
	m.OnTicked(func(context.Context, int, time.Time) bool { return true })

	if !m.HandleTicked(context.Background(), 0, time.Now()) {
		t.Error("HandleTicked should return true when all handlers return true")
	}
}

func TestServeMuxHandle(t *testing.T) {
	var m urex.ServeMux
	calls := map[string]int{}

	handler := &testHandler{calls: calls}
	m.Handle(handler)

	ctx := context.Background()
	m.HandleAccept(ctx, 1, 2)
	m.HandleData(ctx, 1, nil)
	m.HandleDisconnect(ctx, 1)

	if calls["accept"] != 1 {
		t.Errorf("accept calls = %d, want 1", calls["accept"])
	}
	if calls["data"] != 1 {
		t.Errorf("data calls = %d, want 1", calls["data"])
	}
	if calls["disconnect"] != 1 {
		t.Errorf("disconnect calls = %d, want 1", calls["disconnect"])
	}
}

func TestServeMuxHandleAny(t *testing.T) {
	var m urex.ServeMux

	called := false
	m.HandleAny(&acceptOnly{fn: func() { called = true }})
	m.HandleAccept(context.Background(), 1, 2)
	if !called {
		t.Error("HandleAny should register AcceptHandler")
	}
}

func TestServeMuxHandleAnyFullHandler(t *testing.T) {
	var m urex.ServeMux
	rec := newAllEventRecorder(true)
	m.HandleAny(rec)

	ctx := context.Background()
	at := time.Unix(11, 22)
	errSentinel := context.DeadlineExceeded

	m.HandleAccept(ctx, 1, 2)
	m.HandleConnect(ctx, 3)
	m.HandleData(ctx, 4, []byte("abc"))
	m.HandleWritten(ctx, 5, 6)
	m.HandleDisconnect(ctx, 7)
	m.HandleClose(ctx, 8)
	m.HandleListen(ctx, 9)
	if !m.HandleTicked(ctx, 10, at) {
		t.Fatal("HandleTicked = false, want registered handler result")
	}
	m.HandleError(ctx, errSentinel)
	m.HandleStop(ctx)

	if rec.accept != 1 || rec.acceptListener != 2 {
		t.Fatalf("accept = (%d,%d), want (1,2)", rec.accept, rec.acceptListener)
	}
	if rec.connect != 3 {
		t.Fatalf("connect = %d, want 3", rec.connect)
	}
	if string(rec.data) != "abc" {
		t.Fatalf("data = %q, want abc", rec.data)
	}
	if rec.writtenConn != 5 || rec.writtenN != 6 {
		t.Fatalf("written = (%d,%d), want (5,6)", rec.writtenConn, rec.writtenN)
	}
	if rec.disconnect != 7 {
		t.Fatalf("disconnect = %d, want 7", rec.disconnect)
	}
	if rec.closeFD != 8 {
		t.Fatalf("close = %d, want 8", rec.closeFD)
	}
	if rec.listen != 9 {
		t.Fatalf("listen = %d, want 9", rec.listen)
	}
	if rec.tickID != 10 || !rec.tickAt.Equal(at) {
		t.Fatalf("tick = (%d,%v), want (10,%v)", rec.tickID, rec.tickAt, at)
	}
	if rec.err != errSentinel {
		t.Fatalf("error = %v, want %v", rec.err, errSentinel)
	}
	if rec.stops != 1 {
		t.Fatalf("stops = %d, want 1", rec.stops)
	}
}

type testHandler struct {
	urex.NoopHandler
	calls map[string]int
}

func (h *testHandler) HandleAccept(context.Context, urex.Conn, urex.Listener) { h.calls["accept"]++ }
func (h *testHandler) HandleData(context.Context, urex.Conn, []byte)          { h.calls["data"]++ }
func (h *testHandler) HandleDisconnect(context.Context, urex.Conn)            { h.calls["disconnect"]++ }

type acceptOnly struct {
	fn func()
}

func (a *acceptOnly) HandleAccept(_ context.Context, _ urex.Conn, _ urex.Listener) {
	a.fn()
}
