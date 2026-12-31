// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex"
)

func TestFramingNestedInput(t *testing.T) {
	oneByte := func(b []byte) int { return min(len(b), 1) }
	for _, tc := range []struct {
		name string
		mw   urex.Middleware
		wire string
		add  string
		want string
	}{
		{"boundary", urex.MessageBoundaryMiddleware(oneByte, urex.WithMessageBoundaryBufferLimit(2)), "ab", "c", "abc"},
		{"stream", urex.FramerMiddlewareWithLimit(4), "\x01a\x01b", "\x01c", "abc"},
		{"packet", urex.FramerMiddlewareWithLimit(1, framer.WithReadProtocol(framer.SeqPacket)), "a", "c", "ac"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			nested, cancel := context.WithCancel(ctx)
			defer cancel()
			next := new(urex.ServeMux)
			h := tc.mw(next)
			var got string
			next.OnData(func(call context.Context, c urex.Conn, data []byte) {
				got += string(data)
				if (call == nested) != (string(data) == "c") {
					t.Errorf("wrong input context for %q", data)
				}
				if got == "a" {
					in := []byte(tc.add)
					h.HandleData(nested, c, in)
					clear(in)
					if string(data) != "a" || got != "a" {
						t.Errorf("active message %q, delivered %q during callback", data, got)
					}
				}
			})
			h.HandleData(ctx, 0, []byte(tc.wire))
			if got != tc.want {
				t.Fatalf("delivered %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFramingNestedOverflow(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mw    urex.Middleware
		wire  string
		queue string
		extra string
		want  string
	}{
		{"boundary", urex.MessageBoundaryMiddleware(urex.LineBoundary(), urex.WithMessageBoundaryBufferLimit(4)), "a\nb\n", "c\n", "", "a\n"},
		{"stream", urex.FramerMiddlewareWithLimit(4), "\x01a\x01b", "\x01c", "\x00", "a"},
		{"packet", urex.FramerMiddlewareWithLimit(1, framer.WithReadProtocol(framer.Datagram)), "a", "c", "d", "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := new(urex.ServeMux)
			h := tc.mw(next)
			var got []string
			var closed int
			next.OnDisconnect(func(context.Context, urex.Conn) { closed++ })
			next.OnData(func(ctx context.Context, c urex.Conn, data []byte) {
				got = append(got, string(data))
				if len(got) == 1 {
					// The unread suffix and this event exactly fill the limit.
					h.HandleData(ctx, c, []byte(tc.queue))
					if closed != 0 {
						t.Fatal("disconnected at the limit")
					}
					h.HandleData(ctx, c, []byte(tc.extra))
					if string(data) != tc.want {
						t.Errorf("borrow changed on disconnect to %q", data)
					}
				}
			})
			h.HandleData(t.Context(), 1, []byte(tc.wire))
			if closed != 1 || !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("disconnects=%d messages=%q", closed, got)
			}
		})
	}
}

func TestMessageBoundaryNestedInput(t *testing.T) {
	ctx := t.Context()
	var h urex.Handler
	var messages []string
	checks := 0
	line := urex.LineBoundary()
	boundary := func(b []byte) int {
		if string(b) == "a" {
			checks++
			if checks == 1 {
				// A partial prefix, an empty event and two more bytes cost four.
				h.HandleData(ctx, 1, nil)
				h.HandleData(ctx, 1, []byte("b\n"))
				h.HandleData(ctx, 2, []byte("z\n"))
				if !slices.Equal(messages, []string{"z\n"}) {
					t.Fatalf("while inspecting the prefix, delivered %q", messages)
				}
			}
		}
		return line(b)
	}
	next := &dataCollector{fn: func(data []byte) { messages = append(messages, string(data)) }}
	h = urex.MessageBoundaryMiddleware(boundary, urex.WithMessageBoundaryBufferLimit(4))(next)
	h.HandleData(ctx, 1, []byte("a"))
	h.HandleData(ctx, 1, []byte("xyz\n"))
	if checks != 2 || !slices.Equal(messages, []string{"z\n", "ab\n", "xyz\n"}) {
		t.Fatalf("prefix checks=%d messages=%q", checks, messages)
	}
}

func TestFramingRetiresBatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		mw   urex.Middleware
		wire string
		head string
		tail string
		want string
	}{
		{"boundary", urex.MessageBoundaryMiddleware(urex.LineBoundary()), "a\nb\n", "c", "\n", "a\nc\n"},
		{"stream", urex.FramerMiddleware(), "\x01a\x01b", "\x01", "c", "ac"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			next := new(urex.ServeMux)
			h := tc.mw(next)
			var got string
			next.OnData(func(ctx context.Context, c urex.Conn, data []byte) {
				first := got == ""
				got += string(data)
				if first {
					h.HandleDisconnect(ctx, c)
					h.HandleAccept(ctx, c, 1)
					h.HandleData(ctx, c, []byte(tc.head))
				}
			})
			h.HandleData(ctx, 0, []byte(tc.wire))
			h.HandleData(ctx, 0, []byte(tc.tail))
			if got != tc.want {
				t.Fatalf("delivered %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMessageBoundaryRetiresDuringCheck(t *testing.T) {
	ctx := t.Context()
	var h urex.Handler
	boundary := func(b []byte) int {
		if len(b) != 0 {
			h.HandleDisconnect(ctx, 1)
		}
		return len(b)
	}
	next := new(urex.CountingHandler)
	h = urex.MessageBoundaryMiddleware(boundary)(next)
	h.HandleData(ctx, 1, []byte("a"))
	if next.Received != 0 {
		t.Fatal("delivered a message after disconnect from the boundary")
	}
}

func TestMessageBoundaryCompactedSuffixOwnership(t *testing.T) {
	var messages []string
	next := &dataCollector{fn: func(data []byte) {
		if cap(data) != len(data) {
			t.Fatalf("message capacity=%d, length=%d", cap(data), len(data))
		}
		messages = append(messages, string(data))
		data[0] = '!'
	}}
	h := urex.MessageBoundaryMiddleware(urex.LineBoundary(), urex.WithMessageBoundaryBufferLimit(12))(next)
	ctx := context.Background()
	input := []byte("one\npa")
	h.HandleData(ctx, 1, input)
	if string(input) != "one\npa" {
		t.Fatal("callback changed caller input")
	}
	clear(input)
	h.HandleData(ctx, 1, []byte("rt\nlast"))
	h.HandleData(ctx, 1, []byte("\n"))
	h.HandleData(ctx, 1, []byte("next\n"))
	if !slices.Equal(messages, []string{"one\n", "part\n", "last\n", "next\n"}) {
		t.Fatalf("messages=%q", messages)
	}
}

type boundaryWorkload struct {
	name  string
	input [][]byte
	bytes int64
}

func boundaryWorkloads() []boundaryWorkload {
	line := append(bytes.Repeat([]byte{'x'}, 31), '\n')
	fragmented := append(bytes.Repeat([]byte{'x'}, 1023), '\n')
	var fragments [][]byte
	for off := 0; off < len(fragmented); off += 64 {
		fragments = append(fragments, fragmented[off:off+64])
	}
	return []boundaryWorkload{
		{"single", [][]byte{line}, int64(len(line))},
		{"batch", [][]byte{bytes.Repeat(line, 32)}, int64(32 * len(line))},
		{"fragmented", fragments, int64(len(fragmented))},
		{"suffix", [][]byte{[]byte("a\nb"), []byte("c\nd"), []byte("e\n")}, 8},
	}
}

func TestMessageBoundaryPreparedInputDoesNotAllocate(t *testing.T) {
	for _, workload := range boundaryWorkloads() {
		t.Run(workload.name, func(t *testing.T) {
			h := urex.MessageBoundaryMiddleware(urex.LineBoundary())(urex.NoopHandler{})
			ctx := context.Background()
			for _, data := range workload.input {
				h.HandleData(ctx, 1, data)
			}
			if n := testing.AllocsPerRun(100, func() {
				for _, data := range workload.input {
					h.HandleData(ctx, 1, data)
				}
			}); n != 0 {
				t.Fatalf("prepared input allocations=%g, want 0", n)
			}
		})
	}
}

func BenchmarkMessageBoundaryPreparedInput(b *testing.B) {
	for _, workload := range boundaryWorkloads() {
		b.Run(workload.name, func(b *testing.B) {
			h := urex.MessageBoundaryMiddleware(urex.LineBoundary())(urex.NoopHandler{})
			ctx := context.Background()
			for _, data := range workload.input {
				h.HandleData(ctx, 1, data)
			}
			b.SetBytes(workload.bytes)
			b.ReportAllocs()
			for b.Loop() {
				for _, data := range workload.input {
					h.HandleData(ctx, 1, data)
				}
			}
		})
	}
}
