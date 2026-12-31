// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"encoding/binary"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/iox"
)

// DefaultFramerBufferLimit is the per-connection wire-byte admission limit
// used by [FramerMiddleware].
const DefaultFramerBufferLimit = 1 << 20

// FramerMiddleware creates a [Middleware] that applies framer-based message
// boundary detection on incoming data. It may invoke the next handler once per
// complete message, including multiple times for one incoming data event.
// A persistent [framer.Decoder] consumes stream input incrementally. Partial
// headers and payloads resume on the next data event without replay or waiting.
//
// The decoder assembles payloads in a reusable per-connection buffer.
// The next handler receives one mutable, callback-scoped slice per
// complete message, with capacity equal to its length. Packet modes copy and
// forward each nonempty incoming event without adding or removing a prefix.
// Nested input for the same connection is copied and decoded in arrival
// order after the current batch. Disconnect drops the connection's remaining
// input. HandleStop drops pending input for all connections before forwarding stop.
// Terminal framer errors drop buffered state and use the bound Runtime's close
// authority when available; standalone use forwards HandleDisconnect.
// In a runtime graph, [ConnFinalizer] retires copied state independently of
// disconnect event routing.
//
// Setup and assembly-buffer growth may allocate. Prepared complete and
// fragmented messages reuse their storage and decoder state.
//
// opts configure read protocol, byte order and payload limit at middleware
// construction; options must not depend on being invoked per message. Retry
// options have no effect: decoding performs no I/O or waiting. Consistent
// custom byte orders are normalized to big or little endian during setup.
// Typical usage for TCP with length-prefixed framing:
//
//	mw := urex.FramerMiddleware(framer.WithReadTCP())
func FramerMiddleware(opts ...framer.Option) Middleware {
	return FramerMiddlewareWithLimit(DefaultFramerBufferLimit, opts...)
}

// FramerMiddlewareWithLimit is FramerMiddleware with an explicit finite
// per-connection wire-byte limit. Non-positive limits use
// DefaultFramerBufferLimit. An incoming event, the incomplete frame's
// consumed wire bytes, the unread suffix and any queued input must fit
// this limit. A declared frame must fit with its header before the
// decoder allocates payload storage.
// The same limit is the default payload limit; a stricter
// framer.WithReadLimit option may still be supplied.
func FramerMiddlewareWithLimit(maxBufferedBytes int, opts ...framer.Option) Middleware {
	if maxBufferedBytes < 1 {
		maxBufferedBytes = DefaultFramerBufferLimit
	}
	o := framer.Options{
		ReadByteOrder: binary.BigEndian, WriteByteOrder: binary.BigEndian,
		ReadProto: framer.BinaryStream, WriteProto: framer.BinaryStream,
		ReadLimit: maxBufferedBytes, RetryDelay: -1,
	}
	applyOptions(opts, func(opt framer.Option) { opt(&o) })
	// Match Reader's consistent custom-byte-order contract at this cold boundary.
	var order binary.ByteOrder = binary.BigEndian
	probe := [2]byte{1, 0}
	if o.ReadByteOrder != nil && o.ReadByteOrder.Uint16(probe[:]) == 1 {
		order = binary.LittleEndian
	}
	limit := min(uint64(maxBufferedBytes), 1<<56-1)
	if o.ReadLimit > 0 {
		limit = min(limit, uint64(o.ReadLimit))
	}
	// The normalized order and bounded 56-bit limit are valid codec arguments.
	decoder, _ := framer.NewDecoder(order, limit)
	packet := o.ReadProto == framer.SeqPacket || o.ReadProto == framer.Datagram
	readLimit := o.ReadLimit
	return func(next Handler) Handler {
		return &framerHandler{
			connMiddleware:   newConnMiddleware(next, nil),
			decoder:          decoder,
			packet:           packet,
			readLimit:        readLimit,
			maxBufferedBytes: maxBufferedBytes,
			readers:          make(map[Conn]*connFramer),
		}
	}
}

type connFramer struct {
	input    frameInput
	decoder  framer.Decoder
	msg      []byte
	wireSize int
}

type framerHandler struct {
	connMiddleware
	decoder          framer.Decoder
	packet           bool
	readLimit        int
	maxBufferedBytes int
	readers          map[Conn]*connFramer
}

func (h *framerHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	if len(data) == 0 {
		return
	}
	cf := h.readers[conn]
	if cf == nil {
		if !borrowAdmission(h.rt.get(), conn).live() {
			return
		}
		cf = &connFramer{decoder: h.decoder}
		h.readers[conn] = cf
	}
	if h.packet && h.readLimit > 0 && len(data) > h.readLimit {
		h.fail(ctx, conn)
		return
	}
	run := cf.input.begin(ctx, data, h.maxBufferedBytes, func() { h.fail(ctx, conn) })
	for run {
		h.decode(ctx, conn, cf, data)
		ctx, data, run = cf.input.next()
	}
}

func (h *framerHandler) decode(ctx context.Context, conn Conn, cf *connFramer, data []byte) {
	if h.packet {
		cf.prepare(len(data))
		cf.msg = append(cf.msg, data...)
		cf.input.unread -= len(data)
		h.next.HandleData(ctx, conn, cf.msg[:len(cf.msg):len(cf.msg)])
		return
	}
	for len(data) > 0 {
		n, chunk, err := cf.decoder.Decode(data)
		cf.wireSize += n
		data = data[n:]
		if !iox.IsProgress(err) {
			h.fail(ctx, conn)
			return
		}
		if chunk.Begin {
			headerSize := cf.wireSize - len(chunk.Data)
			if chunk.Length > uint64(h.maxBufferedBytes-headerSize) {
				h.fail(ctx, conn)
				return
			}
			cf.prepare(int(chunk.Length))
		}
		cf.msg = append(cf.msg, chunk.Data...)
		if chunk.End {
			cf.input.unread -= cf.wireSize
			cf.wireSize = 0
			h.next.HandleData(ctx, conn, cf.msg[:len(cf.msg):len(cf.msg)])
			if !cf.input.running {
				return
			}
		}
	}
}

func (cf *connFramer) prepare(size int) {
	if cap(cf.msg) < size {
		cf.msg = make([]byte, 0, alignedBufferCapacity(size))
	} else {
		cf.msg = cf.msg[:0]
	}
}

func alignedBufferCapacity(size int) int {
	aligned := AlignBufferSize(size)
	if aligned < size {
		return size
	}
	return aligned
}

func (h *framerHandler) fail(ctx context.Context, conn Conn) {
	if rt := h.rt.get(); rt != nil {
		closeConn(ctx, rt, conn)
	} else {
		h.HandleDisconnect(ctx, conn)
	}
}

func (h *framerHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	if !h.registered {
		h.FinalizeConn(conn)
	}
	h.next.HandleDisconnect(ctx, conn)
}

func (h *framerHandler) HandleStop(ctx context.Context) {
	for conn := range h.readers {
		h.FinalizeConn(conn)
	}
	h.next.HandleStop(ctx)
}

func (h *framerHandler) FinalizeConn(conn Conn) {
	if cf := h.readers[conn]; cf != nil {
		cf.input = frameInput{}
		delete(h.readers, conn)
	}
}
