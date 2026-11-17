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

func TestNoopHandlerSatisfiesHandler(t *testing.T) {
	var h urex.Handler = urex.NoopHandler{}
	_ = h
}

func TestNoopHandlerMethods(t *testing.T) {
	h := urex.NoopHandler{}
	ctx := context.Background()

	h.HandleAccept(ctx, 1, 2)
	h.HandleConnect(ctx, 1)
	h.HandleData(ctx, 1, []byte("hello"))
	h.HandleWritten(ctx, 1, 5)
	h.HandleDisconnect(ctx, 1)
	h.HandleClose(ctx, 1)
	h.HandleListen(ctx, 2)
	h.HandleError(ctx, nil)
	h.HandleStop(ctx)

	if !h.HandleTicked(ctx, 0, time.Now()) {
		t.Error("NoopHandler.HandleTicked should return true")
	}
}

func TestCombineHandlersForwardsAllEvents(t *testing.T) {
	a := newAllEventRecorder(true)
	b := newAllEventRecorder(false)
	h := urex.CombineHandlers(a, b)
	ctx := context.Background()
	at := time.Unix(1, 2)
	errSentinel := context.Canceled

	h.HandleAccept(ctx, 1, 10)
	h.HandleConnect(ctx, 2)
	h.HandleData(ctx, 3, []byte("abc"))
	h.HandleWritten(ctx, 4, 5)
	h.HandleDisconnect(ctx, 6)
	h.HandleClose(ctx, 7)
	h.HandleListen(ctx, 8)
	if h.HandleTicked(ctx, 9, at) {
		t.Fatal("HandleTicked = true, want false when any child returns false")
	}
	h.HandleError(ctx, errSentinel)
	h.HandleStop(ctx)

	for name, r := range map[string]*allEventRecorder{"a": a, "b": b} {
		if r.accept != 1 || r.acceptListener != 10 {
			t.Fatalf("%s accept = (%d,%d), want (1,10)", name, r.accept, r.acceptListener)
		}
		if r.connect != 2 {
			t.Fatalf("%s connect = %d, want 2", name, r.connect)
		}
		if string(r.data) != "abc" {
			t.Fatalf("%s data = %q, want abc", name, r.data)
		}
		if r.writtenConn != 4 || r.writtenN != 5 {
			t.Fatalf("%s written = (%d,%d), want (4,5)", name, r.writtenConn, r.writtenN)
		}
		if r.disconnect != 6 {
			t.Fatalf("%s disconnect = %d, want 6", name, r.disconnect)
		}
		if r.closeFD != 7 {
			t.Fatalf("%s close = %d, want 7", name, r.closeFD)
		}
		if r.listen != 8 {
			t.Fatalf("%s listen = %d, want 8", name, r.listen)
		}
		if r.tickID != 9 || !r.tickAt.Equal(at) {
			t.Fatalf("%s tick = (%d,%v), want (9,%v)", name, r.tickID, r.tickAt, at)
		}
		if r.err != errSentinel {
			t.Fatalf("%s err = %v, want %v", name, r.err, errSentinel)
		}
		if r.stops != 1 {
			t.Fatalf("%s stops = %d, want 1", name, r.stops)
		}
	}
}

type allEventRecorder struct {
	urex.NoopHandler
	tickRet        bool
	accept         urex.Conn
	acceptListener urex.Listener
	connect        urex.Conn
	data           []byte
	writtenConn    urex.Conn
	writtenN       int
	disconnect     urex.Conn
	closeFD        int32
	listen         urex.Listener
	tickID         int
	tickAt         time.Time
	err            error
	stops          int
}

func newAllEventRecorder(tickRet bool) *allEventRecorder {
	return &allEventRecorder{tickRet: tickRet}
}

func (r *allEventRecorder) HandleAccept(_ context.Context, conn urex.Conn, listener urex.Listener) {
	r.accept = conn
	r.acceptListener = listener
}

func (r *allEventRecorder) HandleConnect(_ context.Context, conn urex.Conn) {
	r.connect = conn
}

func (r *allEventRecorder) HandleData(_ context.Context, _ urex.Conn, data []byte) {
	r.data = append(r.data[:0], data...)
}

func (r *allEventRecorder) HandleWritten(_ context.Context, conn urex.Conn, n int) {
	r.writtenConn = conn
	r.writtenN = n
}

func (r *allEventRecorder) HandleDisconnect(_ context.Context, conn urex.Conn) {
	r.disconnect = conn
}

func (r *allEventRecorder) HandleClose(_ context.Context, fd int32) {
	r.closeFD = fd
}

func (r *allEventRecorder) HandleListen(_ context.Context, listener urex.Listener) {
	r.listen = listener
}

func (r *allEventRecorder) HandleTicked(_ context.Context, id int, at time.Time) bool {
	r.tickID = id
	r.tickAt = at
	return r.tickRet
}

func (r *allEventRecorder) HandleError(_ context.Context, err error) {
	r.err = err
}

func (r *allEventRecorder) HandleStop(context.Context) {
	r.stops++
}
