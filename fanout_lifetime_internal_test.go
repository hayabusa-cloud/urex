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

func TestFanoutRetirementPrefix(t *testing.T) {
	const conn, other = Conn(11), Conn(12)
	const full = "abab"
	for cut := 0; cut <= len(full); cut++ {
		var rt *Runtime
		var trace []byte
		mux := new(ServeMux)
		for _, mark := range []byte("ab") {
			mux.OnData(func(_ context.Context, c Conn, _ []byte) {
				trace = append(trace, mark)
				if len(trace) == 1 {
					if err := rt.Close(other); err != nil {
						t.Fatal(err)
					}
					rt.openConn(other)
				}
				if len(trace) == cut {
					if err := rt.Close(c); err != nil {
						t.Fatal(err)
					}
					rt.openConn(c)
				}
			})
		}
		// The same mux occurs twice. Its second visit is a distinct path.
		rt = protocolReuseRuntime(CombineHandlers(mux, mux), conn)
		rt.openConn(other)
		rt.handler.HandleData(context.Background(), conn, nil)
		want := full
		if cut != 0 {
			want = full[:cut]
		}
		if string(trace) != want {
			t.Fatalf("cut %d delivered %q, want %q", cut, trace, want)
		}
	}
}

// Force immediate reuse at the same address, even though normal native
// dispatch defers reclamation until the current callback has returned.
func reuseSendSlot(t *testing.T, rt *Runtime, conn Conn) {
	t.Helper()
	slot := rt.sends[conn]
	gen := slot.endpoint.generation
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	*slot = connSendState{endpoint: Endpoint{generation: gen + 1}}
	rt.sends[conn], rt.connBufs[conn] = slot, nil
}

func TestAcceptCallbackReusedSendSlot(t *testing.T) {
	const conn = Conn(11)
	for _, mode := range []string{"approve", "reject", "track"} {
		t.Run(mode, func(t *testing.T) {
			var rt *Runtime
			next := new(fanoutEventRecorder)
			var h Handler
			var ps *Participants[int]
			if mode == "track" {
				track, players := ConnectionTrackingMiddleware(func(c Conn) int {
					reuseSendSlot(t, rt, c)
					return 1
				})
				h, ps = track(next), players
			} else {
				h = AcceptFilterMiddleware(nil, func(c Conn, _ Listener) bool {
					reuseSendSlot(t, rt, c)
					return mode == "approve"
				})(next)
			}
			rt = protocolReuseRuntime(h, conn)
			rt.handler.HandleAccept(t.Context(), conn, 7)
			if slot := rt.sends[conn]; slot == nil || slot.endpoint.generation != 1 || next.accepts != 0 {
				t.Fatalf("replacement slot=%p accepts=%d", slot, next.accepts)
			}
			if ps != nil && ps.Len() != 0 {
				t.Fatal("published old state after replacement")
			}
		})
	}
}

func TestGuardedDispatchReusedSendSlot(t *testing.T) {
	const conn = Conn(11)
	for _, test := range []struct {
		at              string
		checks, reports int
	}{{"code", 0, 0}, {"rule", 1, 0}, {"error", 1, 1}} {
		t.Run(test.at, func(t *testing.T) {
			var rt *Runtime
			m := NewConnContextMap()
			checked, reported := 0, 0
			next := new(ServeMux)
			next.OnData(func(context.Context, Conn, []byte) { t.Error("delivered stale data") })
			next.OnError(func(_ context.Context, err error) {
				if _, ok := err.(*GuardViolation); !ok || test.at != "error" {
					t.Fatalf("unexpected error %v", err)
				}
				reported++
				reuseSendSlot(t, rt, conn)
			})
			rule := RequireConn("check", func(ConnContext) bool {
				checked++
				if test.at == "rule" {
					reuseSendSlot(t, rt, conn)
				}
				return test.at != "error"
			})
			guard := GuardMiddleware(nil, m, rule)(next)
			d := NewCodeDispatcher(new(HandlerTree), guard, func([]byte) EventCode {
				if test.at == "code" {
					reuseSendSlot(t, rt, conn)
				}
				return 1
			})
			rt = protocolReuseRuntime(WithConnContext(m)(d), conn)
			rt.handler.HandleAccept(t.Context(), conn, 7)
			rt.handler.HandleData(t.Context(), conn, nil)
			if slot := rt.sends[conn]; slot == nil || slot.endpoint.generation != 1 {
				t.Fatal("expected a live replacement")
			}
			if checked != test.checks || reported != test.reports {
				t.Fatalf("checked=%d reported=%d", checked, reported)
			}
		})
	}
}

func TestBufferedCallbacksReusedSendSlot(t *testing.T) {
	const conn = Conn(11)
	for _, mode := range []string{"boundary", "message", "frame"} {
		t.Run(mode, func(t *testing.T) {
			var rt *Runtime
			calls := 0
			next := new(ServeMux)
			next.OnData(func(context.Context, Conn, []byte) {
				calls++
				reuseSendSlot(t, rt, conn)
			})
			var h Handler
			if mode == "frame" {
				h = FramerMiddleware(framer.WithReadTCP())(next)
			} else {
				h = MessageBoundaryMiddleware(func(buf []byte) int {
					if mode == "boundary" {
						reuseSendSlot(t, rt, conn)
					}
					return min(len(buf), 2)
				})(next)
			}
			rt = protocolReuseRuntime(h, conn)
			rt.handler.HandleData(t.Context(), conn, []byte{1, 'a', 1, 'b'})
			want := 1
			if mode == "boundary" {
				want = 0
			}
			if slot := rt.sends[conn]; slot == nil || slot.endpoint.generation != 1 || calls != want {
				t.Fatalf("replacement slot=%p deliveries=%d, want %d", slot, calls, want)
			}
			if mw, ok := h.(*messageBoundaryHandler); ok {
				if _, found := mw.buffers[conn]; found {
					t.Fatal("republished a retired suffix")
				}
			}
		})
	}
}

func TestFanoutReusedSendSlot(t *testing.T) {
	const conn = Conn(11)
	var rt *Runtime
	mux := new(ServeMux)
	mux.OnData(func(_ context.Context, c Conn, _ []byte) {
		reuseSendSlot(t, rt, c)
	})
	late := new(fanoutEventRecorder)
	mux.OnData(late.HandleData)
	rt = protocolReuseRuntime(CombineHandlers(mux, late), conn)
	rt.sends[conn].endpoint.generation = 1
	rt.handler.HandleData(context.Background(), conn, nil)
	if late.data != 0 {
		t.Fatalf("delivered the previous generation's event %d more times", late.data)
	}
}

func TestFanoutRegistrationDuringDelivery(t *testing.T) {
	const conn = Conn(11)
	mux := new(ServeMux)
	late := new(fanoutEventRecorder)
	mux.OnData(func(context.Context, Conn, []byte) { mux.OnData(late.HandleData) })
	rt := newDispatchRuntimeForTest(mux, conn)
	for want := range 3 {
		rt.handler.HandleData(context.Background(), conn, nil)
		if late.data != want {
			t.Fatalf("later registrations received %d calls, want %d", late.data, want)
		}
		late.data = 0
	}
}

func TestFanoutDataAllocations(t *testing.T) {
	const conn = Conn(11)
	ctx := context.Background()
	for _, combined := range []bool{false, true} {
		for _, count := range []int{1, 2, 8} {
			rec := new(fanoutEventRecorder)
			h := fanoutDataHandler(rec, count, combined)
			h.HandleData(ctx, conn, nil)
			if rec.data != count {
				t.Fatalf("standalone delivered %d calls, want %d", rec.data, count)
			}
			rt := newDispatchRuntimeForTest(h, conn)
			allocs := testing.AllocsPerRun(100, func() {
				rt.handler.HandleData(ctx, conn, nil)
			})
			if allocs != 0 {
				t.Fatalf("combined=%t count=%d allocated %v times per event", combined, count, allocs)
			}
		}
	}
}

func fanoutDataHandler(rec *fanoutEventRecorder, count int, combined bool) Handler {
	if combined {
		handlers := make([]Handler, count)
		for i := range handlers {
			handlers[i] = rec
		}
		return CombineHandlers(handlers...)
	}
	mux := new(ServeMux)
	for range count {
		mux.OnData(rec.HandleData)
	}
	return mux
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
