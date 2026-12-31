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

type closeAfterFirstMessageHandler struct {
	NoopHandler
	rt       *Runtime
	payloads [][]byte
}

func (h *closeAfterFirstMessageHandler) HandleData(_ context.Context, conn Conn, data []byte) {
	h.payloads = append(h.payloads, append([]byte(nil), data...))
	if len(h.payloads) == 1 {
		h.rt.beginClose(conn)
	}
}

type terminalMiddlewareRecorder struct {
	NoopHandler
	data        int
	disconnects int
	disconnect  Conn
	errors      []error
}

func (h *terminalMiddlewareRecorder) HandleData(context.Context, Conn, []byte) {
	h.data++
}

func (h *terminalMiddlewareRecorder) HandleDisconnect(_ context.Context, conn Conn) {
	h.disconnect = conn
	h.disconnects++
}

func (h *terminalMiddlewareRecorder) HandleError(_ context.Context, err error) {
	h.errors = append(h.errors, err)
}

func newDispatchRuntimeForTest(h Handler, conn Conn) *Runtime {
	rt := withTestSendStorage(&Runtime{
		handler:  h,
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
	})
	bindRuntimeGraph(h, rt)
	return rt
}

func TestFramingRetiresQueuedInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		mw   Middleware
		wire string
	}{
		{"boundary", MessageBoundaryMiddleware(LineBoundary()), "a\n"},
		{"stream", FramerMiddleware(), "\x01a"},
		{"packet", FramerMiddleware(framer.WithReadProtocol(framer.Datagram)), "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := new(ServeMux)
			h := tc.mw(next)
			rt := newDispatchRuntimeForTest(h, 1)
			calls := 0
			next.OnData(func(ctx context.Context, conn Conn, data []byte) {
				calls++
				if calls == 1 {
					h.HandleData(ctx, conn, []byte(tc.wire))
					rt.beginClose(conn)
					// The admission is retired even without disconnect delivery.
					h.HandleData(ctx, conn, []byte(tc.wire))
				}
			})
			h.HandleData(t.Context(), 1, []byte(tc.wire))
			if calls != 1 {
				t.Fatalf("delivered %d messages, want 1", calls)
			}
		})
	}
}

func TestFramingStopRetiresInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mw     Middleware
		batch  string
		nested string
	}{
		{"boundary", MessageBoundaryMiddleware(LineBoundary()), "a\nb\n", "c\n"},
		{"stream", FramerMiddleware(), "\x01a\x01b", "\x01c"},
		{"packet", FramerMiddleware(framer.WithReadProtocol(framer.Datagram)), "a", "c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := new(ServeMux)
			h := tc.mw(next)
			var trace string
			next.OnStop(func(context.Context) {
				trace += "!"
				switch d := h.(type) {
				case *messageBoundaryHandler:
					if len(d.buffers) != 0 {
						t.Error("stop observed live boundary buffers")
					}
				case *framerHandler:
					if len(d.readers) != 0 {
						t.Error("stop observed live frame readers")
					}
				}
			})
			next.OnData(func(ctx context.Context, conn Conn, data []byte) {
				trace += string(data[:1])
				if data[0] != 'a' {
					return
				}
				// Stop with two active decoders, each holding queued input.
				h.HandleData(ctx, conn, []byte(tc.nested))
				if conn == 1 {
					h.HandleData(ctx, 2, []byte(tc.batch))
				} else {
					h.HandleStop(ctx)
				}
				if data[0] != 'a' {
					t.Errorf("stop changed borrowed message to %q", data)
				}
			})
			h.HandleData(t.Context(), 1, []byte(tc.batch))
			if trace != "aa!" {
				t.Fatalf("delivery order = %q, want aa!", trace)
			}
		})
	}
}

func TestFramingStackInputDoesNotAllocate(t *testing.T) {
	boundary := MessageBoundaryMiddleware(LineBoundary())(NoopHandler{}).(*messageBoundaryHandler)
	stream := FramerMiddleware()(NoopHandler{}).(*framerHandler)
	ctx := t.Context()
	// Build the input inside the measured call so an escaping borrow counts.
	if n := testing.AllocsPerRun(100, func() {
		boundary.HandleData(ctx, 1, []byte{'a', '\n'})
		stream.HandleData(ctx, 1, []byte{1, 'a'})
	}); n != 0 {
		t.Fatalf("allocated %g times per prepared pair of reads", n)
	}
}

func TestMessageBoundaryMiddlewareStopsAfterDownstreamClose(t *testing.T) {
	next := &closeAfterFirstMessageHandler{}
	handler := MessageBoundaryMiddleware(LineBoundary())(next)
	mw, ok := handler.(*messageBoundaryHandler)
	if !ok {
		t.Fatalf("handler = %T, want *messageBoundaryHandler", handler)
	}

	rt := newDispatchRuntimeForTest(handler, 1)
	next.rt = rt

	handler.HandleData(context.Background(), 1, []byte("first\nsecond\n"))

	if len(next.payloads) != 1 {
		t.Fatalf("payload count = %d, want 1", len(next.payloads))
	}
	if got := string(next.payloads[0]); got != "first\n" {
		t.Fatalf("first payload = %q, want %q", got, "first\n")
	}
	if _, ok := mw.buffers[1]; ok {
		t.Fatal("buffer state should be cleared after downstream close")
	}
}

func TestMessageBoundaryReusableStorageRetires(t *testing.T) {
	for _, mode := range []string{"finalize", "disconnect", "overflow"} {
		t.Run(mode, func(t *testing.T) {
			h := MessageBoundaryMiddleware(LineBoundary(), WithMessageBoundaryBufferLimit(8))(NoopHandler{}).(*messageBoundaryHandler)
			ctx := context.Background()
			h.HandleData(ctx, 1, []byte("done\n"))
			if b := h.buffers[1]; b == nil || len(b.buf) != 0 || cap(b.buf) == 0 {
				t.Fatal("completed batch did not retain reusable storage")
			}
			switch mode {
			case "finalize":
				h.FinalizeConn(1)
			case "disconnect":
				h.HandleDisconnect(ctx, 1)
			case "overflow":
				h.HandleData(ctx, 1, []byte("oversized"))
			}
			if _, ok := h.buffers[1]; ok {
				t.Fatal("retirement retained cached storage")
			}
		})
	}
}

func TestFramerMiddlewareStopsAfterDownstreamClose(t *testing.T) {
	next := &closeAfterFirstMessageHandler{}
	handler := FramerMiddleware(framer.WithReadTCP())(next)
	mw, ok := handler.(*framerHandler)
	if !ok {
		t.Fatalf("handler = %T, want *framerHandler", handler)
	}

	rt := newDispatchRuntimeForTest(handler, 1)
	next.rt = rt

	handler.HandleData(context.Background(), 1, []byte{1, 'a', 1, 'b'})

	if len(next.payloads) != 1 {
		t.Fatalf("payload count = %d, want 1", len(next.payloads))
	}
	if got := string(next.payloads[0]); got != "a" {
		t.Fatalf("first payload = %q, want %q", got, "a")
	}
	if _, ok := mw.readers[1]; ok {
		t.Fatal("reader state should be cleared after downstream close")
	}
}

func TestMessageBoundaryMiddlewareTerminalErrorUsesRuntimeClose(t *testing.T) {
	const conn = Conn(30)
	next := &terminalMiddlewareRecorder{}
	handler := MessageBoundaryMiddleware(func([]byte) int { return -1 })(next)
	mw, ok := handler.(*messageBoundaryHandler)
	if !ok {
		t.Fatalf("handler = %T, want *messageBoundaryHandler", handler)
	}
	rt := newDispatchRuntimeForTest(handler, conn)
	rt.closeStarter = func(got Conn) error {
		if got != conn {
			t.Fatalf("close conn = %d, want %d", got, conn)
		}
		return nil
	}

	handler.HandleData(context.Background(), conn, []byte("bad"))

	if next.data != 0 {
		t.Fatalf("data calls = %d, want 0 after protocol error", next.data)
	}
	if next.disconnects != 1 || next.disconnect != conn {
		t.Fatalf("disconnect = (%d,%d), want (1,%d)", next.disconnects, next.disconnect, conn)
	}
	if len(next.errors) != 0 {
		t.Fatalf("errors = %v, want none", next.errors)
	}
	if _, ok := rt.connBufs[conn]; ok {
		t.Fatal("connBufs should be removed by Runtime.Close")
	}
	if !rt.isClosing(conn) {
		t.Fatal("connection should be marked closing after Runtime.Close")
	}
	if _, ok := mw.buffers[conn]; ok {
		t.Fatal("boundary buffer should be cleared after terminal error")
	}
}

func TestFramerMiddlewareTerminalErrorUsesRuntimeClose(t *testing.T) {
	const conn = Conn(31)
	next := &terminalMiddlewareRecorder{}
	handler := FramerMiddleware(
		framer.WithReadProtocol(framer.SeqPacket),
		framer.WithReadLimit(4),
	)(next)
	mw, ok := handler.(*framerHandler)
	if !ok {
		t.Fatalf("handler = %T, want *framerHandler", handler)
	}
	rt := newDispatchRuntimeForTest(handler, conn)
	rt.closeStarter = func(got Conn) error {
		if got != conn {
			t.Fatalf("close conn = %d, want %d", got, conn)
		}
		return nil
	}

	handler.HandleData(context.Background(), conn, []byte("too-large"))

	if next.data != 0 {
		t.Fatalf("data calls = %d, want 0 after framer terminal error", next.data)
	}
	if next.disconnects != 1 || next.disconnect != conn {
		t.Fatalf("disconnect = (%d,%d), want (1,%d)", next.disconnects, next.disconnect, conn)
	}
	if len(next.errors) != 0 {
		t.Fatalf("errors = %v, want none", next.errors)
	}
	if _, ok := rt.connBufs[conn]; ok {
		t.Fatal("connBufs should be removed by Runtime.Close")
	}
	if !rt.isClosing(conn) {
		t.Fatal("connection should be marked closing after Runtime.Close")
	}
	if _, ok := mw.readers[conn]; ok {
		t.Fatal("framer state should be cleared after terminal error")
	}
}
