// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"slices"

	"code.hybscloud.com/cove"
)

// frameInput gives the outermost call exclusive use of one decoder. Unread
// wire bytes include a partial message, the current suffix and queued input.
// Release the whole message charge before lending its bytes to a callback.
// FinalizeConn removes the decoder and clears running before notification.
// A replacement on the same descriptor always has its own frameInput.
type frameInput struct {
	queued  []cove.View[context.Context, []byte]
	unread  int
	running bool
}

// begin grants the caller the decoder, queues a nested event or reports
// overflow. The caller passes its borrowed input directly to the decoder.
func (in *frameInput) begin(ctx context.Context, data []byte, limit int, overflow func()) bool {
	cost := len(data)
	if in.running {
		cost = pendingDataCost(data)
	}
	if cost > limit-in.unread {
		overflow()
		return false
	}
	in.unread += cost
	if in.running {
		in.queued = append(in.queued, cove.Observe(ctx, slices.Clone(data)))
		return false
	}
	in.running = true
	return true
}

func (in *frameInput) next() (context.Context, []byte, bool) {
	if len(in.queued) == 0 {
		in.running = false
		return nil, nil, false
	}
	event := in.queued[0]
	if len(in.queued) == 1 {
		in.queued = nil
	} else {
		clear(in.queued[:1])
		in.queued = in.queued[1:]
	}
	if len(event.Value) == 0 {
		// Empty events cost one unit only while queued.
		in.unread--
	}
	return event.Ctx, event.Value, true
}

// DefaultMessageBoundaryBufferLimit is the maximum number of stream bytes
// accumulated per connection by MessageBoundaryMiddleware unless replaced
// with [WithMessageBoundaryBufferLimit].
const DefaultMessageBoundaryBufferLimit = 1 << 20

// MessageBoundaryOptions configures [MessageBoundaryMiddleware].
type MessageBoundaryOptions struct {
	// MaxBufferedBytes limits accumulated stream bytes per connection;
	// backing storage may have larger capacity. Non-positive values use
	// DefaultMessageBoundaryBufferLimit.
	MaxBufferedBytes int
}

// MessageBoundaryOption changes MessageBoundaryMiddleware configuration.
type MessageBoundaryOption func(*MessageBoundaryOptions)

// WithMessageBoundaryBufferLimit sets the maximum stream bytes accumulated
// for one connection. Non-positive values restore the finite default.
func WithMessageBoundaryBufferLimit(limit int) MessageBoundaryOption {
	return func(opts *MessageBoundaryOptions) {
		if limit > 0 {
			opts.MaxBufferedBytes = limit
		} else {
			opts.MaxBufferedBytes = DefaultMessageBoundaryBufferLimit
		}
	}
}

// MessageBoundaryMiddleware reassembles message boundaries from a stream
// of variable-length data events. It accumulates received bytes in a
// per-connection buffer and invokes the next handler's HandleData
// only when a complete message is available, as determined by the boundary
// function.
//
// boundary receives the accumulated buffer and returns the length of the
// first complete message, or 0 if no complete message is available yet.
// A negative return, or a return larger than the accumulated buffer, signals a
// protocol error; buffered state is dropped. In a Runtime-bound handler graph
// the connection is closed through Runtime close authority; standalone
// middleware forwards HandleDisconnect to the downstream handler. Accumulated
// bytes are bounded by DefaultMessageBoundaryBufferLimit unless a
// different positive limit is supplied.
// In a runtime graph, copied state is also retired through [ConnFinalizer],
// independently of disconnect event routing.
//
// Complete batches reuse the connection's buffer; an incomplete suffix is
// compacted once after delivery. Capacity remains owned until retirement.
// Setup and growth may allocate. Delivered slices are mutable callback-scoped
// views with capacity equal to length; callers must not retain them.
// Nested data for the same connection is copied and decoded in arrival order
// after this batch. Unread and queued bytes share the limit. Each queued empty
// event costs one byte. Disconnect drops the connection's remaining input.
// HandleStop drops pending input for all connections before forwarding stop.
func MessageBoundaryMiddleware(boundary func(buf []byte) int, options ...MessageBoundaryOption) Middleware {
	opts := MessageBoundaryOptions{MaxBufferedBytes: DefaultMessageBoundaryBufferLimit}
	applyOptions(options, func(option MessageBoundaryOption) {
		if option != nil {
			option(&opts)
		}
	})
	if opts.MaxBufferedBytes < 1 {
		opts.MaxBufferedBytes = DefaultMessageBoundaryBufferLimit
	}
	return func(next Handler) Handler {
		return &messageBoundaryHandler{
			connMiddleware:   newConnMiddleware(next, nil),
			boundary:         boundary,
			buffers:          make(map[Conn]*messageBuffer),
			maxBufferedBytes: opts.MaxBufferedBytes,
		}
	}
}

type messageBoundaryHandler struct {
	connMiddleware
	boundary         func([]byte) int
	buffers          map[Conn]*messageBuffer
	maxBufferedBytes int
}

type messageBuffer struct {
	input frameInput
	buf   []byte
}

func (h *messageBoundaryHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	b := h.buffers[conn]
	if b == nil {
		if !borrowAdmission(h.rt.get(), conn).live() {
			return
		}
		b = new(messageBuffer)
		h.buffers[conn] = b
	}
	run := b.input.begin(ctx, data, h.maxBufferedBytes, func() { h.fail(ctx, conn) })
	for run {
		h.decode(ctx, conn, b, data)
		ctx, data, run = b.input.next()
	}
}

func (h *messageBoundaryHandler) decode(ctx context.Context, conn Conn, b *messageBuffer, data []byte) {
	storage := append(b.buf, data...)
	buf := storage
	for {
		n := h.boundary(buf)
		if !b.input.running {
			return
		}
		if n == 0 {
			if len(buf) < len(storage) {
				// All message borrows have ended; preserve the pending suffix
				// and the full capacity for the next data event.
				copy(storage, buf)
			}
			b.buf = storage[:len(buf)]
			return
		}
		if n < 0 || n > len(buf) {
			h.fail(ctx, conn)
			return
		}

		b.input.unread -= n
		h.next.HandleData(ctx, conn, buf[:n:n])
		if !b.input.running {
			return
		}
		buf = buf[n:]
	}
}

func (h *messageBoundaryHandler) fail(ctx context.Context, conn Conn) {
	if rt := h.rt.get(); rt != nil {
		closeConn(ctx, rt, conn)
	} else {
		h.HandleDisconnect(ctx, conn)
	}
}

func (h *messageBoundaryHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	if !h.registered {
		h.FinalizeConn(conn)
	}
	h.next.HandleDisconnect(ctx, conn)
}

func (h *messageBoundaryHandler) HandleStop(ctx context.Context) {
	for conn := range h.buffers {
		h.FinalizeConn(conn)
	}
	h.next.HandleStop(ctx)
}

func (h *messageBoundaryHandler) FinalizeConn(conn Conn) {
	if b := h.buffers[conn]; b != nil {
		b.input = frameInput{}
		delete(h.buffers, conn)
	}
}

// LengthPrefixedBoundary returns a boundary function for messages prefixed
// with a 4-byte big-endian length header. The length includes the header.
func LengthPrefixedBoundary() func([]byte) int {
	return func(buf []byte) int {
		if len(buf) < 4 {
			return 0
		}
		msgLen := int(buf[0])<<24 | int(buf[1])<<16 | int(buf[2])<<8 | int(buf[3])
		if msgLen < 4 {
			return -1 // invalid length
		}
		if len(buf) < msgLen {
			return 0
		}
		return msgLen
	}
}

// LineBoundary returns a boundary function for newline-delimited messages.
func LineBoundary() func([]byte) int {
	return func(buf []byte) int {
		for i, b := range buf {
			if b == '\n' {
				return i + 1
			}
		}
		return 0
	}
}
