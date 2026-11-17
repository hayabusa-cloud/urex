// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"testing"

	"code.hybscloud.com/framer"
)

func TestCombineHandlersStopsConnectionFanoutAfterClose(t *testing.T) {
	tests := []struct {
		name string
		fire func(Handler, Conn)
		got  func(*fanoutEventRecorder) int
	}{
		{
			name: "accept",
			fire: func(h Handler, conn Conn) {
				h.HandleAccept(context.Background(), conn, 1)
			},
			got: func(r *fanoutEventRecorder) int { return r.accepts },
		},
		{
			name: "connect",
			fire: func(h Handler, conn Conn) {
				h.HandleConnect(context.Background(), conn)
			},
			got: func(r *fanoutEventRecorder) int { return r.connects },
		},
		{
			name: "data",
			fire: func(h Handler, conn Conn) {
				h.HandleData(context.Background(), conn, []byte("payload"))
			},
			got: func(r *fanoutEventRecorder) int { return r.data },
		},
		{
			name: "written",
			fire: func(h Handler, conn Conn) {
				h.HandleWritten(context.Background(), conn, 7)
			},
			got: func(r *fanoutEventRecorder) int { return r.written },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := Conn(10)
			rt := newFanoutRuntime(conn)
			afterClose := new(fanoutEventRecorder)
			h := CombineHandlers(&fanoutCloseHandler{rt: rt}, afterClose)
			bindRuntimeGraph(h, rt)

			tt.fire(h, conn)

			if got := tt.got(afterClose); got != 0 {
				t.Fatalf("post-close %s calls = %d, want 0", tt.name, got)
			}
		})
	}
}

func TestCombineHandlersPreservesConnectionFanoutAfterStopWhenConnLive(t *testing.T) {
	tests := []struct {
		name string
		fire func(Handler, Conn)
		got  func(*fanoutEventRecorder) int
	}{
		{
			name: "accept",
			fire: func(h Handler, conn Conn) {
				h.HandleAccept(context.Background(), conn, 1)
			},
			got: func(r *fanoutEventRecorder) int { return r.accepts },
		},
		{
			name: "connect",
			fire: func(h Handler, conn Conn) {
				h.HandleConnect(context.Background(), conn)
			},
			got: func(r *fanoutEventRecorder) int { return r.connects },
		},
		{
			name: "data",
			fire: func(h Handler, conn Conn) {
				h.HandleData(context.Background(), conn, []byte("payload"))
			},
			got: func(r *fanoutEventRecorder) int { return r.data },
		},
		{
			name: "written",
			fire: func(h Handler, conn Conn) {
				h.HandleWritten(context.Background(), conn, 7)
			},
			got: func(r *fanoutEventRecorder) int { return r.written },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := Conn(20)
			rt := newFanoutRuntime(conn)
			rt.stopped = true
			first := new(fanoutEventRecorder)
			second := new(fanoutEventRecorder)
			h := CombineHandlers(first, second)
			bindRuntimeGraph(h, rt)

			tt.fire(h, conn)

			if got := tt.got(first); got != 1 {
				t.Fatalf("first stopped %s calls = %d, want 1", tt.name, got)
			}
			if got := tt.got(second); got != 1 {
				t.Fatalf("second stopped %s calls = %d, want 1", tt.name, got)
			}
		})
	}
}

func TestServeMuxStopsConnectionFanoutAfterClose(t *testing.T) {
	tests := []struct {
		name     string
		register func(*ServeMux, *Runtime, *fanoutEventRecorder)
		fire     func(*ServeMux, Conn)
		got      func(*fanoutEventRecorder) int
	}{
		{
			name: "accept",
			register: func(m *ServeMux, rt *Runtime, r *fanoutEventRecorder) {
				m.OnAccept(func(_ context.Context, conn Conn, _ Listener) { rt.beginClose(conn) })
				m.OnAccept(r.HandleAccept)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleAccept(context.Background(), conn, 1)
			},
			got: func(r *fanoutEventRecorder) int { return r.accepts },
		},
		{
			name: "connect",
			register: func(m *ServeMux, rt *Runtime, r *fanoutEventRecorder) {
				m.OnConnect(func(_ context.Context, conn Conn) { rt.beginClose(conn) })
				m.OnConnect(r.HandleConnect)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleConnect(context.Background(), conn)
			},
			got: func(r *fanoutEventRecorder) int { return r.connects },
		},
		{
			name: "data",
			register: func(m *ServeMux, rt *Runtime, r *fanoutEventRecorder) {
				m.OnData(func(_ context.Context, conn Conn, _ []byte) { rt.beginClose(conn) })
				m.OnData(r.HandleData)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleData(context.Background(), conn, []byte("payload"))
			},
			got: func(r *fanoutEventRecorder) int { return r.data },
		},
		{
			name: "written",
			register: func(m *ServeMux, rt *Runtime, r *fanoutEventRecorder) {
				m.OnWritten(func(_ context.Context, conn Conn, _ int) { rt.beginClose(conn) })
				m.OnWritten(r.HandleWritten)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleWritten(context.Background(), conn, 7)
			},
			got: func(r *fanoutEventRecorder) int { return r.written },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := Conn(11)
			rt := newFanoutRuntime(conn)
			afterClose := new(fanoutEventRecorder)
			mux := new(ServeMux)
			bindRuntimeGraph(mux, rt)
			tt.register(mux, rt, afterClose)

			tt.fire(mux, conn)

			if got := tt.got(afterClose); got != 0 {
				t.Fatalf("post-close %s callbacks = %d, want 0", tt.name, got)
			}
		})
	}
}

func TestServeMuxPreservesConnectionFanoutAfterStopWhenConnLive(t *testing.T) {
	tests := []struct {
		name     string
		register func(*ServeMux, *fanoutEventRecorder, *fanoutEventRecorder)
		fire     func(*ServeMux, Conn)
		got      func(*fanoutEventRecorder) int
	}{
		{
			name: "accept",
			register: func(m *ServeMux, first, second *fanoutEventRecorder) {
				m.OnAccept(first.HandleAccept)
				m.OnAccept(second.HandleAccept)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleAccept(context.Background(), conn, 1)
			},
			got: func(r *fanoutEventRecorder) int { return r.accepts },
		},
		{
			name: "connect",
			register: func(m *ServeMux, first, second *fanoutEventRecorder) {
				m.OnConnect(first.HandleConnect)
				m.OnConnect(second.HandleConnect)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleConnect(context.Background(), conn)
			},
			got: func(r *fanoutEventRecorder) int { return r.connects },
		},
		{
			name: "data",
			register: func(m *ServeMux, first, second *fanoutEventRecorder) {
				m.OnData(first.HandleData)
				m.OnData(second.HandleData)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleData(context.Background(), conn, []byte("payload"))
			},
			got: func(r *fanoutEventRecorder) int { return r.data },
		},
		{
			name: "written",
			register: func(m *ServeMux, first, second *fanoutEventRecorder) {
				m.OnWritten(first.HandleWritten)
				m.OnWritten(second.HandleWritten)
			},
			fire: func(m *ServeMux, conn Conn) {
				m.HandleWritten(context.Background(), conn, 7)
			},
			got: func(r *fanoutEventRecorder) int { return r.written },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := Conn(21)
			rt := newFanoutRuntime(conn)
			rt.stopped = true
			first := new(fanoutEventRecorder)
			second := new(fanoutEventRecorder)
			mux := new(ServeMux)
			bindRuntimeGraph(mux, rt)
			tt.register(mux, first, second)

			tt.fire(mux, conn)

			if got := tt.got(first); got != 1 {
				t.Fatalf("first stopped %s callbacks = %d, want 1", tt.name, got)
			}
			if got := tt.got(second); got != 1 {
				t.Fatalf("second stopped %s callbacks = %d, want 1", tt.name, got)
			}
		})
	}
}

func TestHandlerTreeSameCodeStopsConnectionFanoutAfterClose(t *testing.T) {
	conn := Conn(12)
	rt := newFanoutRuntime(conn)
	afterClose := new(fanoutEventRecorder)

	tree := new(HandlerTree)
	tree.Register(0x0042, &fanoutCloseHandler{rt: rt})
	tree.Register(0x0042, afterClose)
	tree.Build()

	dispatcher := NewCodeDispatcher(tree, NoopHandler{}, func([]byte) EventCode {
		return 0x0042
	})
	bindRuntimeGraph(dispatcher, rt)

	dispatcher.HandleData(context.Background(), conn, []byte("payload"))

	if afterClose.data != 0 {
		t.Fatalf("post-close HandlerTree data calls = %d, want 0", afterClose.data)
	}
}

func TestHandlerTreeSameCodePreservesConnectionFanoutAfterStopWhenConnLive(t *testing.T) {
	conn := Conn(22)
	rt := newFanoutRuntime(conn)
	rt.stopped = true
	first := new(fanoutEventRecorder)
	second := new(fanoutEventRecorder)

	tree := new(HandlerTree)
	tree.Register(0x0042, first)
	tree.Register(0x0042, second)
	tree.Build()

	dispatcher := NewCodeDispatcher(tree, NoopHandler{}, func([]byte) EventCode {
		return 0x0042
	})
	bindRuntimeGraph(dispatcher, rt)

	dispatcher.HandleData(context.Background(), conn, []byte("payload"))

	if first.data != 1 || second.data != 1 {
		t.Fatalf("stopped HandlerTree data calls = (%d,%d), want (1,1)", first.data, second.data)
	}
}

func TestBufferedMiddlewaresPreserveLogicalFanoutAfterStopWhenConnLive(t *testing.T) {
	t.Run("message boundary", func(t *testing.T) {
		next := new(fanoutEventRecorder)
		handler := MessageBoundaryMiddleware(LineBoundary())(next)
		rt := newDispatchRuntimeForTest(handler, 23)
		rt.stopped = true

		handler.HandleData(context.Background(), 23, []byte("first\nsecond\n"))

		if next.data != 2 {
			t.Fatalf("stopped message boundary data calls = %d, want 2", next.data)
		}
	})

	t.Run("framer", func(t *testing.T) {
		next := new(fanoutEventRecorder)
		handler := FramerMiddleware(framer.WithReadTCP())(next)
		rt := newDispatchRuntimeForTest(handler, 24)
		rt.stopped = true

		handler.HandleData(context.Background(), 24, []byte{1, 'a', 1, 'b'})

		if next.data != 2 {
			t.Fatalf("stopped framer data calls = %d, want 2", next.data)
		}
	})
}

func TestFanoutCleanupEventsStillBroadcastAfterClose(t *testing.T) {
	conn := Conn(13)
	rt := newFanoutRuntime(conn)
	first := new(fanoutEventRecorder)
	second := new(fanoutEventRecorder)
	h := CombineHandlers(first, second)
	bindRuntimeGraph(h, rt)
	rt.beginClose(conn)

	h.HandleDisconnect(context.Background(), conn)
	h.HandleClose(context.Background(), int32(conn))

	if first.disconnects != 1 || second.disconnects != 1 {
		t.Fatalf("disconnect calls = (%d,%d), want (1,1)", first.disconnects, second.disconnects)
	}
	if first.closes != 1 || second.closes != 1 {
		t.Fatalf("close calls = (%d,%d), want (1,1)", first.closes, second.closes)
	}
}

func newFanoutRuntime(conn Conn) *Runtime {
	return withTestSendStorage(&Runtime{
		handler:  NoopHandler{},
		connBufs: map[Conn][]byte{conn: make([]byte, 1)},
		closing:  make(map[Conn]struct{}),
	})
}

type fanoutCloseHandler struct {
	NoopHandler
	rt *Runtime
}

func (h *fanoutCloseHandler) close(conn Conn) {
	h.rt.beginClose(conn)
}

func (h *fanoutCloseHandler) HandleAccept(_ context.Context, conn Conn, _ Listener) {
	h.close(conn)
}

func (h *fanoutCloseHandler) HandleConnect(_ context.Context, conn Conn) {
	h.close(conn)
}

func (h *fanoutCloseHandler) HandleData(_ context.Context, conn Conn, _ []byte) {
	h.close(conn)
}

func (h *fanoutCloseHandler) HandleWritten(_ context.Context, conn Conn, _ int) {
	h.close(conn)
}

type fanoutEventRecorder struct {
	NoopHandler
	accepts     int
	connects    int
	data        int
	written     int
	disconnects int
	closes      int
}

func (r *fanoutEventRecorder) HandleAccept(context.Context, Conn, Listener) { r.accepts++ }
func (r *fanoutEventRecorder) HandleConnect(context.Context, Conn)          { r.connects++ }
func (r *fanoutEventRecorder) HandleData(context.Context, Conn, []byte)     { r.data++ }
func (r *fanoutEventRecorder) HandleWritten(context.Context, Conn, int)     { r.written++ }
func (r *fanoutEventRecorder) HandleDisconnect(context.Context, Conn)       { r.disconnects++ }
func (r *fanoutEventRecorder) HandleClose(context.Context, int32)           { r.closes++ }
