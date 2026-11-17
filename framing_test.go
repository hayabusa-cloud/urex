// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex"
)

func TestFramerMiddlewareSeqPacketForwardsEvents(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(framer.WithReadProtocol(framer.SeqPacket)))
	ctx := context.Background()

	h.HandleData(ctx, 11, []byte("packet"))
	if len(rec.messages) != 1 || rec.messages[0] != "packet" {
		t.Fatalf("messages = %v, want [packet]", rec.messages)
	}

	h.HandleWritten(ctx, 11, 6)
	if rec.writtenConn != 11 || rec.writtenN != 6 {
		t.Fatalf("written = (%d,%d), want (11,6)", rec.writtenConn, rec.writtenN)
	}

	h.HandleDisconnect(ctx, 11)
	if rec.disconnect != 11 {
		t.Fatalf("disconnect = %d, want 11", rec.disconnect)
	}
}

func TestFramerMiddlewareSeqPacketDoesNotSplitLargePacket(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(framer.WithReadProtocol(framer.SeqPacket)))
	packet := strings.Repeat("x", 5000)

	h.HandleData(context.Background(), 12, []byte(packet))
	if len(rec.messages) != 1 {
		t.Fatalf("message count = %d, want 1", len(rec.messages))
	}
	if rec.messages[0] != packet {
		t.Fatalf("message length = %d, want %d", len(rec.messages[0]), len(packet))
	}
}

func TestFramerMiddlewareStreamReassemblesSplitFrame(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(framer.WithReadProtocol(framer.BinaryStream)))
	wire := framedBytes(t, []byte("hello"))

	h.HandleData(context.Background(), 13, wire[:3])
	if len(rec.messages) != 0 {
		t.Fatalf("messages after partial frame = %v, want none", rec.messages)
	}
	h.HandleData(context.Background(), 13, wire[3:])
	if len(rec.messages) != 1 || rec.messages[0] != "hello" {
		t.Fatalf("messages = %v, want [hello]", rec.messages)
	}
}

func TestFramerMiddlewareForcesNonblockingDecoder(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(
		framer.WithReadProtocol(framer.BinaryStream),
		framer.WithBlock(),
	))
	wire := framedBytes(t, []byte("hello"))

	h.HandleData(context.Background(), 21, wire[:len(wire)-1])
	if len(rec.messages) != 0 {
		t.Fatalf("messages after partial frame = %v, want none", rec.messages)
	}
	h.HandleData(context.Background(), 21, wire[len(wire)-1:])
	if len(rec.messages) != 1 || rec.messages[0] != "hello" {
		t.Fatalf("messages = %v, want [hello]", rec.messages)
	}
}

func TestFramerMiddlewareStreamReassemblesLargeFrame(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(framer.WithReadProtocol(framer.BinaryStream)))
	payload := []byte(strings.Repeat("y", 5000))
	wire := framedBytes(t, payload)

	h.HandleData(context.Background(), 14, wire)
	if len(rec.messages) != 1 {
		t.Fatalf("message count = %d, want 1", len(rec.messages))
	}
	if rec.messages[0] != string(payload) {
		t.Fatalf("message length = %d, want %d", len(rec.messages[0]), len(payload))
	}
}

func TestFramerMiddlewareStreamDispatchesMultipleFrames(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(framer.WithReadProtocol(framer.BinaryStream)))
	wire := framedBytes(t, []byte("one"), []byte("two"))

	h.HandleData(context.Background(), 15, wire)
	if len(rec.messages) != 2 || rec.messages[0] != "one" || rec.messages[1] != "two" {
		t.Fatalf("messages = %v, want [one two]", rec.messages)
	}
}

func TestFramerMiddlewareStreamDispatchesZeroLengthFrame(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(framer.WithReadProtocol(framer.BinaryStream)))
	wire := framedBytes(t, nil, []byte("next"))

	h.HandleData(context.Background(), 22, wire)
	if len(rec.messages) != 2 || rec.messages[0] != "" || rec.messages[1] != "next" {
		t.Fatalf("messages = %q, want [\"\" \"next\"]", rec.messages)
	}
}

func TestFramerMiddlewareStreamTerminalErrorDropsState(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(
		framer.WithReadProtocol(framer.BinaryStream),
		framer.WithReadLimit(4),
	))

	h.HandleData(context.Background(), 16, framedBytes(t, []byte("too-large")))
	if len(rec.messages) != 0 {
		t.Fatalf("messages after terminal frame error = %v, want none", rec.messages)
	}
	if rec.disconnects != 1 || rec.disconnect != 16 {
		t.Fatalf("disconnect = (%d,%d), want (1,16)", rec.disconnects, rec.disconnect)
	}

	h.HandleData(context.Background(), 18, framedBytes(t, []byte("ok")))
	if len(rec.messages) != 1 || rec.messages[0] != "ok" {
		t.Fatalf("messages on different connection after terminal error = %v, want [ok]", rec.messages)
	}
}

func TestFramerMiddlewareSeqPacketTerminalErrorDropsState(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddleware(
		framer.WithReadProtocol(framer.SeqPacket),
		framer.WithReadLimit(4),
	))

	h.HandleData(context.Background(), 17, []byte("too-large"))
	if len(rec.messages) != 0 {
		t.Fatalf("messages after oversized packet = %v, want none", rec.messages)
	}
	if rec.disconnects != 1 || rec.disconnect != 17 {
		t.Fatalf("disconnect = (%d,%d), want (1,17)", rec.disconnects, rec.disconnect)
	}

	h.HandleData(context.Background(), 19, []byte("ok"))
	if len(rec.messages) != 1 || rec.messages[0] != "ok" {
		t.Fatalf("messages on different connection after packet terminal error = %v, want [ok]", rec.messages)
	}
}

func TestFramerMiddlewareEnforcesWireBufferLimit(t *testing.T) {
	rec := &framerRecorder{}
	h := urex.Apply(rec, urex.FramerMiddlewareWithLimit(
		4,
		framer.WithReadProtocol(framer.BinaryStream),
	))

	h.HandleData(context.Background(), 20, []byte{0xff, 0, 0, 0})
	h.HandleData(context.Background(), 20, []byte{'x'})

	if len(rec.messages) != 0 {
		t.Fatalf("messages = %v, want none after wire buffer overflow", rec.messages)
	}
	if rec.disconnects != 1 || rec.disconnect != 20 {
		t.Fatalf("disconnect = (%d,%d), want (1,20)", rec.disconnects, rec.disconnect)
	}
}

func framedBytes(t *testing.T, messages ...[]byte) []byte {
	t.Helper()
	var wire bytes.Buffer
	w := framer.NewWriter(&wire, framer.WithWriteProtocol(framer.BinaryStream))
	for _, msg := range messages {
		n, err := w.Write(msg)
		if err != nil {
			t.Fatalf("write frame: %v", err)
		}
		if n != len(msg) {
			t.Fatalf("write frame bytes = %d, want %d", n, len(msg))
		}
	}
	out, err := io.ReadAll(&wire)
	if err != nil {
		t.Fatalf("read wire: %v", err)
	}
	return out
}

type framerRecorder struct {
	urex.NoopHandler
	messages    []string
	writtenConn urex.Conn
	writtenN    int
	disconnect  urex.Conn
	disconnects int
}

func (r *framerRecorder) HandleData(_ context.Context, _ urex.Conn, data []byte) {
	r.messages = append(r.messages, string(data))
}

func (r *framerRecorder) HandleWritten(_ context.Context, conn urex.Conn, n int) {
	r.writtenConn = conn
	r.writtenN = n
}

func (r *framerRecorder) HandleDisconnect(_ context.Context, conn urex.Conn) {
	r.disconnect = conn
	r.disconnects++
}
