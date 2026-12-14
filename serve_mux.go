// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"time"
)

// ServeMux is an event multiplexer that dispatches events to registered
// callback functions. The zero value is ready to use.
//
// Accept, connect, data, and written callbacks run in registration order until
// an earlier callback closes the connection, including when its descriptor is
// reused. These lifetime checks apply when bound to a runtime. Disconnect and
// close events reach every registered callback. For HandleTicked, all callbacks
// run and the results are AND-combined: the timer continues only if every
// callback returns true.
type ServeMux struct {
	onAccept     []func(context.Context, Conn, Listener)
	onConnect    []func(context.Context, Conn)
	onData       []func(context.Context, Conn, []byte)
	onWritten    []func(context.Context, Conn, int)
	onDisconnect []func(context.Context, Conn)
	onClose      []func(context.Context, int32)
	onListen     []func(context.Context, Listener)
	onTicked     []func(context.Context, int, time.Time) bool
	onError      []func(context.Context, error)
	onStop       []func(context.Context)
	registered   []any
	rt           *Runtime
}

// compile-time assertion
var _ Handler = (*ServeMux)(nil)

// Handle registers h for all events under the rules of [ServeMux.HandleAny].
func (m *ServeMux) Handle(h Handler) {
	m.HandleAny(h)
}

// HandleAny registers h for whichever fine-grained handler interfaces it
// implements. Pass a child provider as a non-nil pointer, even when it
// inherits child traversal by embedding a *ServeMux or *CodeDispatcher.
//
// An unbound mux defers graph validation to [NewRuntime]. A bound mux
// validates before binding or registering any callbacks. It panics with
// [ErrInvalidHandlerGraph] for a nil node, a nil pointer on the path to a
// built-in receiver, a child provider passed by value or a new service.
// Existing [Driver] and [Datagrams] services may be shared.
// A node owned by another runtime causes a panic with [ErrHandlerBound].
func (m *ServeMux) HandleAny(h any) {
	if m.rt != nil {
		if err := validateAnyRuntime(h, m.rt, make(map[runtimeNodeID]struct{})); err != nil {
			panic(err)
		}
		bindRuntimeGraph(h, m.rt)
	}
	m.registered = append(m.registered, h)
	if v, ok := h.(AcceptHandler); ok {
		m.OnAccept(v.HandleAccept)
	}
	if v, ok := h.(ConnectHandler); ok {
		m.OnConnect(v.HandleConnect)
	}
	if v, ok := h.(DataHandler); ok {
		m.OnData(v.HandleData)
	}
	if v, ok := h.(WrittenHandler); ok {
		m.OnWritten(v.HandleWritten)
	}
	if v, ok := h.(DisconnectHandler); ok {
		m.OnDisconnect(v.HandleDisconnect)
	}
	if v, ok := h.(CloseHandler); ok {
		m.OnClose(v.HandleClose)
	}
	if v, ok := h.(ListenHandler); ok {
		m.OnListen(v.HandleListen)
	}
	if v, ok := h.(TickedHandler); ok {
		m.OnTicked(v.HandleTicked)
	}
	if v, ok := h.(ErrorHandler); ok {
		m.OnError(v.HandleError)
	}
	if v, ok := h.(StopHandler); ok {
		m.OnStop(v.HandleStop)
	}
}

// --- Dispatch methods (Handler interface) ---

func (m *ServeMux) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	admission := startFanout(m.rt, conn, len(m.onAccept))
	for i, fn := range m.onAccept {
		if !admission.allows(i) {
			return
		}
		fn(ctx, conn, listener)
	}
}

func (m *ServeMux) HandleConnect(ctx context.Context, conn Conn) {
	admission := startFanout(m.rt, conn, len(m.onConnect))
	for i, fn := range m.onConnect {
		if !admission.allows(i) {
			return
		}
		fn(ctx, conn)
	}
}

func (m *ServeMux) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := startFanout(m.rt, conn, len(m.onData))
	for i, fn := range m.onData {
		if !admission.allows(i) {
			return
		}
		fn(ctx, conn, data)
	}
}

func (m *ServeMux) HandleWritten(ctx context.Context, conn Conn, n int) {
	admission := startFanout(m.rt, conn, len(m.onWritten))
	for i, fn := range m.onWritten {
		if !admission.allows(i) {
			return
		}
		fn(ctx, conn, n)
	}
}

func (m *ServeMux) HandleDisconnect(ctx context.Context, conn Conn) {
	for _, fn := range m.onDisconnect {
		fn(ctx, conn)
	}
}

func (m *ServeMux) HandleClose(ctx context.Context, fd int32) {
	for _, fn := range m.onClose {
		fn(ctx, fd)
	}
}

func (m *ServeMux) HandleListen(ctx context.Context, listener Listener) {
	for _, fn := range m.onListen {
		fn(ctx, listener)
	}
}

func (m *ServeMux) HandleTicked(ctx context.Context, id int, at time.Time) bool {
	cont := true
	for _, fn := range m.onTicked {
		if !fn(ctx, id, at) {
			cont = false
		}
	}
	return cont
}

func (m *ServeMux) HandleError(ctx context.Context, err error) {
	for _, fn := range m.onError {
		fn(ctx, err)
	}
}

func (m *ServeMux) HandleStop(ctx context.Context) {
	for _, fn := range m.onStop {
		fn(ctx)
	}
}

// --- Registration methods (Subscriber) ---

// OnAccept registers a callback for connection acceptance events.
func (m *ServeMux) OnAccept(fn func(context.Context, Conn, Listener)) {
	m.onAccept = append(m.onAccept, fn)
}

// OnConnect registers a callback for outbound connection completion events.
func (m *ServeMux) OnConnect(fn func(context.Context, Conn)) {
	m.onConnect = append(m.onConnect, fn)
}

// OnData registers a callback for received data events.
func (m *ServeMux) OnData(fn func(context.Context, Conn, []byte)) {
	m.onData = append(m.onData, fn)
}

// OnWritten registers a callback for completed write events.
func (m *ServeMux) OnWritten(fn func(context.Context, Conn, int)) {
	m.onWritten = append(m.onWritten, fn)
}

// OnDisconnect registers a callback for disconnection events.
func (m *ServeMux) OnDisconnect(fn func(context.Context, Conn)) {
	m.onDisconnect = append(m.onDisconnect, fn)
}

// OnClose registers a callback for fd closure events.
func (m *ServeMux) OnClose(fn func(context.Context, int32)) {
	m.onClose = append(m.onClose, fn)
}

// OnListen registers a callback for listener creation events.
func (m *ServeMux) OnListen(fn func(context.Context, Listener)) {
	m.onListen = append(m.onListen, fn)
}

// OnTicked registers a callback for timer tick events.
func (m *ServeMux) OnTicked(fn func(context.Context, int, time.Time) bool) {
	m.onTicked = append(m.onTicked, fn)
}

// OnError registers a callback for error events.
func (m *ServeMux) OnError(fn func(context.Context, error)) {
	m.onError = append(m.onError, fn)
}

// OnStop registers a callback for shutdown events.
func (m *ServeMux) OnStop(fn func(context.Context)) {
	m.onStop = append(m.onStop, fn)
}

// Embedding can promote traversal while hiding a separate binder. Keep
// ownership and child expansion on the same receiver, even through aliases.
type muxBinding ServeMux

func (m *ServeMux) runtimeChildren() []any {
	return []any{(*muxBinding)(m)}
}

func (m *muxBinding) bindRuntime(rt *Runtime)        { m.rt = rt }
func (m *muxBinding) runtimeOwner() (*Runtime, bool) { return m.rt, true }
func (m *muxBinding) runtimeChildren() []any         { return m.registered }
