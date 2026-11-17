// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"
	"strconv"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex"
)

type framingByteOrder struct{ binary.ByteOrder }

func TestFramerMiddlewareIncrementalByteOrders(t *testing.T) {
	for _, order := range []binary.ByteOrder{
		binary.BigEndian, binary.LittleEndian, binary.NativeEndian,
		framingByteOrder{binary.BigEndian}, framingByteOrder{binary.LittleEndian},
	} {
		t.Run(order.String(), func(t *testing.T) {
			for _, size := range []int{1, 254, 65536} {
				t.Run(strconv.Itoa(size), func(t *testing.T) {
					payload := bytes.Repeat([]byte{'x'}, size)
					var wire bytes.Buffer
					writer := framer.NewWriter(&wire, framer.WithByteOrder(order))
					if _, err := writer.Write(payload); err != nil {
						t.Fatal(err)
					}
					if _, err := writer.Write(nil); err != nil {
						t.Fatal(err)
					}
					rec := new(framerRecorder)
					h := urex.FramerMiddleware(framer.WithReadByteOrder(order))(rec)
					// Reuse and overwrite the same input storage after every call.
					var input [1]byte
					for _, v := range wire.Bytes() {
						input[0] = v
						h.HandleData(context.Background(), 1, input[:])
						input[0] = 0xcc
					}
					if !slices.Equal(rec.messages, []string{string(payload), ""}) || rec.disconnects != 0 {
						t.Fatalf("messages=%d disconnects=%d", len(rec.messages), rec.disconnects)
					}
				})
			}
		})
	}
}

func TestFramerMiddlewareRejectsDeclaredWireOverflow(t *testing.T) {
	rec := new(framerRecorder)
	h := urex.FramerMiddlewareWithLimit(8, framer.WithReadLimit(0))(rec)
	// Eight payload bytes would fit the payload limit but not the wire budget.
	h.HandleData(context.Background(), 1, []byte{8})
	if rec.disconnects != 1 || len(rec.messages) != 0 {
		t.Fatalf("messages=%v disconnects=%d", rec.messages, rec.disconnects)
	}
	// Reusing the identity after retirement starts with a fresh decoder.
	h.HandleData(context.Background(), 1, []byte{1, 'x'})
	if !slices.Equal(rec.messages, []string{"x"}) {
		t.Fatalf("messages=%v", rec.messages)
	}
}

func TestFramerMiddlewareBatchAdmissionIsAtomic(t *testing.T) {
	rec := new(framerRecorder)
	h := urex.FramerMiddlewareWithLimit(4)(rec)
	h.HandleData(context.Background(), 1, []byte{3, 'a'})
	// Completing the pending frame followed by another frame exceeds this
	// event's admission budget; none of the new bytes may be delivered.
	h.HandleData(context.Background(), 1, []byte{'b', 'c', 0})
	if rec.disconnects != 1 || len(rec.messages) != 0 {
		t.Fatalf("messages=%v disconnects=%d", rec.messages, rec.disconnects)
	}
}

func TestFramerMiddlewareCallbackCopy(t *testing.T) {
	for _, proto := range []framer.Protocol{framer.BinaryStream, framer.SeqPacket, framer.Datagram} {
		t.Run(strconv.Itoa(int(proto)), func(t *testing.T) {
			wire := []byte("abc")
			if proto == framer.BinaryStream {
				wire = append([]byte{3}, wire...)
			}
			original := bytes.Clone(wire)
			calls := 0
			next := new(urex.ServeMux)
			next.OnData(func(_ context.Context, _ urex.Conn, data []byte) {
				calls++
				if string(data) != "abc" || len(data) != cap(data) {
					t.Fatalf("data=%q len=%d cap=%d", data, len(data), cap(data))
				}
				data[0] = 'z'
			})
			h := urex.FramerMiddleware(framer.WithReadProtocol(proto))(next)
			h.HandleData(context.Background(), 1, wire)
			if calls != 1 || !bytes.Equal(wire, original) {
				t.Fatalf("calls=%d wire=%q", calls, wire)
			}
		})
	}
}

func fragmentedFraming() (urex.Handler, []byte) {
	wire := make([]byte, 3+1024)
	_, _ = framer.EncodeHeader(wire, 1024, binary.BigEndian)
	h := urex.FramerMiddleware()(urex.NoopHandler{})
	h.HandleData(context.Background(), 1, wire)
	return h, wire
}

func TestFramerMiddlewarePreparedFragmentsDoNotAllocate(t *testing.T) {
	h, wire := fragmentedFraming()
	ctx := context.Background()
	if n := testing.AllocsPerRun(100, func() {
		for i := range wire {
			h.HandleData(ctx, 1, wire[i:i+1])
		}
	}); n != 0 {
		t.Fatalf("prepared fragmented message allocations=%g, want 0", n)
	}
}

func BenchmarkFramerMiddlewareFragments(b *testing.B) {
	for _, size := range []int{1, 64, 1027} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			h, wire := fragmentedFraming()
			ctx := context.Background()
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			for b.Loop() {
				for off := 0; off < len(wire); off += size {
					h.HandleData(ctx, 1, wire[off:min(off+size, len(wire))])
				}
			}
		})
	}
}
