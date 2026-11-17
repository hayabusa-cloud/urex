// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"

	"code.hybscloud.com/urex"
)

func TestMessageBoundaryMiddlewareLine(t *testing.T) {
	var messages []string
	inner := &dataCollector{fn: func(data []byte) {
		messages = append(messages, string(data))
	}}

	mw := urex.MessageBoundaryMiddleware(urex.LineBoundary())
	h := urex.Apply(inner, mw)

	ctx := context.Background()
	conn := urex.Conn(1)

	// Partial line, then complete
	h.HandleData(ctx, conn, []byte("hel"))
	if len(messages) != 0 {
		t.Fatalf("expected 0 messages, got %d", len(messages))
	}

	h.HandleData(ctx, conn, []byte("lo\nwor"))
	if len(messages) != 1 || messages[0] != "hello\n" {
		t.Fatalf("expected [hello\\n], got %v", messages)
	}

	h.HandleData(ctx, conn, []byte("ld\n"))
	if len(messages) != 2 || messages[1] != "world\n" {
		t.Fatalf("expected [hello\\n, world\\n], got %v", messages)
	}
}

func TestMessageBoundaryMiddlewareMultipleMessagesInOne(t *testing.T) {
	var messages []string
	inner := &dataCollector{fn: func(data []byte) {
		messages = append(messages, string(data))
	}}

	mw := urex.MessageBoundaryMiddleware(urex.LineBoundary())
	h := urex.Apply(inner, mw)

	h.HandleData(context.Background(), 1, []byte("a\nb\nc\n"))
	if len(messages) != 3 {
		t.Fatalf("expected 3 messages, got %d: %v", len(messages), messages)
	}
}

func TestMessageBoundaryMiddlewareCapsDelegatedMessage(t *testing.T) {
	var messages []string
	var capacities []int
	inner := &dataCollector{fn: func(data []byte) {
		capacities = append(capacities, cap(data))
		messages = append(messages, string(data))
		if len(messages) == 1 {
			_ = append(data, '!')
		}
	}}
	h := urex.Apply(inner, urex.MessageBoundaryMiddleware(urex.LineBoundary()))

	h.HandleData(context.Background(), 1, []byte("a\nb\nxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"))

	if len(messages) < 2 || messages[0] != "a\n" || messages[1] != "b\n" {
		t.Fatalf("messages = %q, want first messages [a\\n b\\n]", messages)
	}
	for i := range 2 {
		if capacities[i] != len(messages[i]) {
			t.Fatalf("message %d capacity = %d, want length %d", i, capacities[i], len(messages[i]))
		}
	}
}

func TestMessageBoundaryMiddlewareLengthPrefixed(t *testing.T) {
	var messages []string
	inner := &dataCollector{fn: func(data []byte) {
		messages = append(messages, string(data[4:]))
	}}

	mw := urex.MessageBoundaryMiddleware(urex.LengthPrefixedBoundary())
	h := urex.Apply(inner, mw)

	ctx := context.Background()
	conn := urex.Conn(1)

	// 4-byte header: length 7 (including header) + 3 bytes payload
	msg := []byte{0, 0, 0, 7, 'f', 'o', 'o'}
	h.HandleData(ctx, conn, msg)
	if len(messages) != 1 || messages[0] != "foo" {
		t.Fatalf("expected [foo], got %v", messages)
	}
}

func TestLengthPrefixedBoundaryEdges(t *testing.T) {
	boundary := urex.LengthPrefixedBoundary()

	if got := boundary([]byte{0, 0, 0}); got != 0 {
		t.Fatalf("short header boundary = %d, want 0", got)
	}
	if got := boundary([]byte{0, 0, 0, 3}); got != -1 {
		t.Fatalf("invalid length boundary = %d, want -1", got)
	}
	if got := boundary([]byte{0, 0, 0, 8, 'a'}); got != 0 {
		t.Fatalf("incomplete body boundary = %d, want 0", got)
	}
	if got := boundary([]byte{0, 0, 0, 8, 'a', 'b', 'c', 'd'}); got != 8 {
		t.Fatalf("complete body boundary = %d, want 8", got)
	}
}

func TestMessageBoundaryMiddlewareProtocolError(t *testing.T) {
	var messages []string
	var disconnects int
	inner := &dataCollector{
		fn: func(data []byte) {
			messages = append(messages, string(data))
		},
		disconnectFn: func() { disconnects++ },
	}

	boundary := func(buf []byte) int {
		if len(buf) > 0 && buf[0] == '!' {
			return -1
		}
		for i, b := range buf {
			if b == '\n' {
				return i + 1
			}
		}
		return 0
	}

	mw := urex.MessageBoundaryMiddleware(boundary)
	h := urex.Apply(inner, mw)

	ctx := context.Background()
	conn := urex.Conn(1)

	h.HandleData(ctx, conn, []byte("!bad"))
	if disconnects != 1 {
		t.Fatalf("disconnect count = %d, want 1", disconnects)
	}
	if len(messages) != 0 {
		t.Fatalf("expected no messages on protocol error, got %v", messages)
	}

	h.HandleData(ctx, conn+1, []byte("ok\n"))
	if disconnects != 1 {
		t.Fatalf("disconnect count after different-connection data = %d, want 1", disconnects)
	}
	if len(messages) != 1 || messages[0] != "ok\n" {
		t.Fatalf("expected [ok\\n] on different connection after protocol error, got %v", messages)
	}
}

func TestMessageBoundaryMiddlewareOversizeBoundaryIsProtocolError(t *testing.T) {
	var messages []string
	var disconnects int
	inner := &dataCollector{
		fn: func(data []byte) {
			messages = append(messages, string(data))
		},
		disconnectFn: func() { disconnects++ },
	}

	oversize := true
	boundary := func(buf []byte) int {
		if oversize {
			return len(buf) + 1
		}
		for i, b := range buf {
			if b == '\n' {
				return i + 1
			}
		}
		return 0
	}

	mw := urex.MessageBoundaryMiddleware(boundary)
	h := urex.Apply(inner, mw)

	ctx := context.Background()
	conn := urex.Conn(1)

	h.HandleData(ctx, conn, []byte("bad"))
	if disconnects != 1 {
		t.Fatalf("disconnect count = %d, want 1", disconnects)
	}
	if len(messages) != 0 {
		t.Fatalf("expected no messages on oversize boundary, got %v", messages)
	}

	oversize = false
	h.HandleData(ctx, conn+1, []byte("ok\n"))
	if disconnects != 1 {
		t.Fatalf("disconnect count after different-connection data = %d, want 1", disconnects)
	}
	if len(messages) != 1 || messages[0] != "ok\n" {
		t.Fatalf("expected [ok\\n] on different connection after oversize boundary, got %v", messages)
	}
}

func TestMessageBoundaryDisconnectCleansUp(t *testing.T) {
	var disconnected bool
	inner := &dataCollector{
		fn:           func([]byte) {},
		disconnectFn: func() { disconnected = true },
	}

	mw := urex.MessageBoundaryMiddleware(urex.LineBoundary())
	h := urex.Apply(inner, mw)

	ctx := context.Background()
	conn := urex.Conn(1)

	h.HandleData(ctx, conn, []byte("partial"))
	h.HandleDisconnect(ctx, conn)

	if !disconnected {
		t.Error("disconnect should propagate")
	}
}

func TestMessageBoundaryMiddlewareEnforcesBufferLimit(t *testing.T) {
	disconnects := 0
	inner := &dataCollector{
		fn:           func([]byte) { t.Fatal("oversized incomplete message was dispatched") },
		disconnectFn: func() { disconnects++ },
	}
	h := urex.Apply(inner, urex.MessageBoundaryMiddleware(
		urex.LineBoundary(),
		urex.WithMessageBoundaryBufferLimit(4),
	))

	h.HandleData(context.Background(), 1, []byte("abcd"))
	h.HandleData(context.Background(), 1, []byte("e"))

	if disconnects != 1 {
		t.Fatalf("disconnects = %d, want 1 after buffer limit", disconnects)
	}
}

func TestMessageBoundaryMiddlewareNormalizesCustomNonPositiveLimit(t *testing.T) {
	var messages []string
	disconnects := 0
	inner := &dataCollector{
		fn:           func(data []byte) { messages = append(messages, string(data)) },
		disconnectFn: func() { disconnects++ },
	}
	h := urex.Apply(inner, urex.MessageBoundaryMiddleware(
		urex.LineBoundary(),
		func(opts *urex.MessageBoundaryOptions) { opts.MaxBufferedBytes = 0 },
	))

	h.HandleData(context.Background(), 1, []byte("ok\n"))

	if disconnects != 0 {
		t.Fatalf("disconnects = %d, want 0", disconnects)
	}
	if len(messages) != 1 || messages[0] != "ok\n" {
		t.Fatalf("messages = %q, want [ok\\n]", messages)
	}
}

type dataCollector struct {
	urex.NoopHandler
	fn           func([]byte)
	disconnectFn func()
}

func (c *dataCollector) HandleData(_ context.Context, _ urex.Conn, data []byte) {
	c.fn(data)
}

func (c *dataCollector) HandleDisconnect(_ context.Context, _ urex.Conn) {
	if c.disconnectFn != nil {
		c.disconnectFn()
	}
}
