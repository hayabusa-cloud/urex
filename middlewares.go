// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import "context"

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
func MessageBoundaryMiddleware(boundary func(buf []byte) int, options ...MessageBoundaryOption) Middleware {
	opts := MessageBoundaryOptions{MaxBufferedBytes: DefaultMessageBoundaryBufferLimit}
	for _, option := range options {
		if option != nil {
			option(&opts)
		}
	}
	if opts.MaxBufferedBytes < 1 {
		opts.MaxBufferedBytes = DefaultMessageBoundaryBufferLimit
	}
	return func(next Handler) Handler {
		return &messageBoundaryHandler{
			delegatingHandler: delegatingHandler{next: next},
			boundary:          boundary,
			buffers:           make(map[Conn][]byte),
			maxBufferedBytes:  opts.MaxBufferedBytes,
			rt:                newRuntimeRef(nil),
		}
	}
}

type messageBoundaryHandler struct {
	delegatingHandler
	boundary         func([]byte) int
	buffers          map[Conn][]byte
	maxBufferedBytes int
	rt               *runtimeRef
}

func (h *messageBoundaryHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := connAdmission(h.rt.get(), conn)
	buf := h.buffers[conn]
	if len(data) > h.maxBufferedBytes-len(buf) {
		h.fail(ctx, conn)
		return
	}
	buf = append(buf, data...)
	h.buffers[conn] = buf
	storage := buf

	for {
		n := h.boundary(buf)
		if !connDispatchContinues(h.rt.get(), conn, admission) {
			if connAdmission(h.rt.get(), conn) == admission {
				delete(h.buffers, conn)
			}
			return
		}
		if n == 0 {
			if len(buf) < len(storage) {
				// All message borrows have ended; preserve the pending suffix
				// and the full capacity for the next data event.
				copy(storage, buf)
				h.buffers[conn] = storage[:len(buf)]
			}
			return
		}
		if n < 0 || n > len(buf) {
			h.fail(ctx, conn)
			return
		}

		h.next.HandleData(ctx, conn, buf[:n:n])
		if !connDispatchContinues(h.rt.get(), conn, admission) {
			if connAdmission(h.rt.get(), conn) == admission {
				delete(h.buffers, conn)
			}
			return
		}
		buf = buf[n:]
		h.buffers[conn] = buf
	}
}

func (h *messageBoundaryHandler) fail(ctx context.Context, conn Conn) {
	delete(h.buffers, conn)
	if rt := h.rt.get(); rt != nil {
		closeConn(ctx, rt, conn)
	} else {
		h.next.HandleDisconnect(ctx, conn)
	}
}

func (h *messageBoundaryHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	delete(h.buffers, conn)
	h.next.HandleDisconnect(ctx, conn)
}

func (h *messageBoundaryHandler) FinalizeConn(conn Conn) { delete(h.buffers, conn) }

func (h *messageBoundaryHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *messageBoundaryHandler) boundRuntime() *Runtime  { return h.rt.get() }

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
