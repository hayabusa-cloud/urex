// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"

	"code.hybscloud.com/iox"
)

// EchoHandler echoes received data back to the sender via the [Runtime].
// Use [NewEchoHandler] to initialize it before registration.
// Embedded [NoopHandler] methods handle all other events.
type EchoHandler struct {
	NoopHandler
	rt *runtimeRef
}

// NewEchoHandler returns an [EchoHandler] bound to the given [Runtime].
// If rt is nil, [NewRuntime] binds the handler automatically when this
// handler graph is installed.
func NewEchoHandler(rt *Runtime) *EchoHandler {
	return &EchoHandler{rt: newRuntimeRef(rt)}
}

// HandleData copies data back to the connection.
func (h *EchoHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	if rt := h.rt.get(); rt != nil {
		sendFromHandler(ctx, rt, conn, data)
	}
}

func (h *EchoHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *EchoHandler) runtimeOwner() (*Runtime, bool) {
	if h == nil || h.rt == nil {
		return nil, false
	}
	return h.rt.get(), true
}

// DiscardHandler silently discards all received data.
type DiscardHandler struct {
	NoopHandler
}

// HandleData discards data without action.
func (DiscardHandler) HandleData(context.Context, Conn, []byte) {}

// ForwardHandler forwards received data from one connection to another
// via the [Runtime]. Use [NewForwardHandler] to supply the destination mapping.
type ForwardHandler struct {
	NoopHandler
	rt    *runtimeRef
	mapFn func(Conn) Conn
}

// NewForwardHandler returns a [ForwardHandler] that maps source connections
// to destination connections using mapFn. If mapFn returns a negative value,
// the data is dropped. If rt is nil, [NewRuntime] binds the handler
// automatically when this handler graph is installed.
func NewForwardHandler(rt *Runtime, mapFn func(Conn) Conn) *ForwardHandler {
	return &ForwardHandler{rt: newRuntimeRef(rt), mapFn: mapFn}
}

// HandleData forwards data to the mapped destination connection.
func (h *ForwardHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	dst := h.mapFn(conn)
	if dst < 0 {
		return
	}
	if rt := h.rt.get(); rt != nil {
		sendFromHandler(ctx, rt, dst, data)
	}
}

func (h *ForwardHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *ForwardHandler) runtimeOwner() (*Runtime, bool) {
	if h == nil || h.rt == nil {
		return nil, false
	}
	return h.rt.get(), true
}

func sendFromHandler(ctx context.Context, rt *Runtime, conn Conn, data []byte) {
	_, err, reported := rt.send(conn, data, nil)
	if err == nil || reported || iox.IsWouldBlock(err) || rt.handler == nil {
		return
	}
	rt.handler.HandleError(ctx, err)
}

// CountingHandler counts accepted connections and received bytes.
// Not safe for concurrent use; access only from the event loop goroutine.
type CountingHandler struct {
	NoopHandler
	Accepted     int64
	Received     int64
	Sent         int64
	Disconnected int64
}

// HandleAccept increments the accepted counter.
func (h *CountingHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	h.Accepted++
}

// HandleData adds the data length to the received counter.
func (h *CountingHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	h.Received += int64(len(data))
}

// HandleWritten adds the written count to the sent counter.
func (h *CountingHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	h.Sent += int64(n)
}

// HandleDisconnect increments the disconnected counter.
func (h *CountingHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.Disconnected++
}
