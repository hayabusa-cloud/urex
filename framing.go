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
// Payload chunks are copied once into a reusable per-connection assembly
// buffer. The next handler receives one mutable, callback-scoped slice per
// complete message, with capacity equal to its length. Packet modes copy and
// forward each nonempty incoming event without adding or removing a prefix.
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
// DefaultFramerBufferLimit. An incoming event plus the incomplete frame's
// consumed wire bytes must fit this limit. Declared frames that cannot fit,
// including their header, are rejected before allocating payload storage.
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
	for _, opt := range opts {
		opt(&o)
	}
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
			delegatingHandler: delegatingHandler{next: next},
			rt:                newRuntimeRef(nil),
			decoder:           decoder,
			packet:            packet,
			readLimit:         readLimit,
			maxBufferedBytes:  maxBufferedBytes,
			readers:           make(map[Conn]*connFramer),
		}
	}
}

type connFramer struct {
	decoder  framer.Decoder
	msg      []byte
	wireSize int
}

type framerHandler struct {
	delegatingHandler
	rt               *runtimeRef
	decoder          framer.Decoder
	packet           bool
	readLimit        int
	maxBufferedBytes int
	readers          map[Conn]*connFramer
}

func (h *framerHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := connAdmission(h.rt.get(), conn)
	cf := h.readers[conn]
	buffered := 0
	if cf != nil {
		buffered = cf.wireSize
	}
	if len(data) > h.maxBufferedBytes-buffered {
		h.fail(ctx, conn)
		return
	}
	if len(data) == 0 {
		return
	}
	if cf == nil {
		cf = &connFramer{decoder: h.decoder}
		h.readers[conn] = cf
	}
	if h.packet {
		if h.readLimit > 0 && len(data) > h.readLimit {
			h.fail(ctx, conn)
			return
		}
		cf.prepare(len(data))
		cf.msg = append(cf.msg, data...)
		h.next.HandleData(ctx, conn, cf.msg[:len(cf.msg):len(cf.msg)])
		return
	}
	for len(data) > 0 {
		n, chunk, err := cf.decoder.Decode(data)
		cf.wireSize += n
		data = data[n:]
		if err != nil && err != ErrMore {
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
			cf.wireSize = 0
			h.next.HandleData(ctx, conn, cf.msg[:len(cf.msg):len(cf.msg)])
			if !connDispatchContinues(h.rt.get(), conn, admission) {
				if h.readers[conn] == cf {
					delete(h.readers, conn)
				}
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
	delete(h.readers, conn)
	if rt := h.rt.get(); rt != nil {
		closeConn(ctx, rt, conn)
	} else {
		h.next.HandleDisconnect(ctx, conn)
	}
}

func (h *framerHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	delete(h.readers, conn)
	h.next.HandleDisconnect(ctx, conn)
}

func (h *framerHandler) FinalizeConn(conn Conn) { delete(h.readers, conn) }

func (h *framerHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *framerHandler) boundRuntime() *Runtime  { return h.rt.get() }
