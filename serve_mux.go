// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"slices"
	"sync/atomic"
	"time"
)

// ServeMux is an event multiplexer that dispatches events to registered
// callback functions. The zero value is ready to use.
//
// A copy keeps the current registrations and runtime binding. Later
// registrations affect only the copy being extended. Assignment shares
// backing arrays, which can keep later entries on another copy alive.
// Use [ServeMux.Clone] for independent registration storage. The runtime
// retains handler pointers bound through any copy. Serialize registration
// with use of the same mux and runtime.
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
	latest       *atomic.Uint64
	revision     uint64
}

// compile-time assertion
var _ Handler = (*ServeMux)(nil)

// Clone copies the current registrations into independent storage.
// The clone shares the existing callbacks, handlers and runtime binding.
func (m *ServeMux) Clone() *ServeMux {
	c := *m
	c.detach(true)
	return &c
}

// One revision covers every list. Only one copy may append past the
// published prefix. A stale copy must limit all lists before extending any.
func (m *ServeMux) beginRegistration() {
	if m.latest == nil {
		return
	}
	if m.latest.CompareAndSwap(m.revision, m.revision+1) {
		m.revision++
		return
	}
	m.detach(false)
}

// Start a new revision history with no writable tail. A stale writer can
// share the prefix until it appends. Clone also separates the stored entries.
func (m *ServeMux) detach(clone bool) {
	m.onAccept = registrationPrefix(m.onAccept, clone)
	m.onConnect = registrationPrefix(m.onConnect, clone)
	m.onData = registrationPrefix(m.onData, clone)
	m.onWritten = registrationPrefix(m.onWritten, clone)
	m.onDisconnect = registrationPrefix(m.onDisconnect, clone)
	m.onClose = registrationPrefix(m.onClose, clone)
	m.onListen = registrationPrefix(m.onListen, clone)
	m.onTicked = registrationPrefix(m.onTicked, clone)
	m.onError = registrationPrefix(m.onError, clone)
	m.onStop = registrationPrefix(m.onStop, clone)
	m.registered = registrationPrefix(m.registered, clone)
	m.latest = nil
	m.revision = 0
}

func registrationPrefix[T any](list []T, clone bool) []T {
	if clone {
		list = slices.Clone(list)
	}
	return slices.Clip(list)
}

// Full lists must grow on the next append. Copies need a shared revision
// only once there is a writable slot beyond a published prefix.
func addRegistration[T any](m *ServeMux, list *[]T, entry T) {
	*list = append(*list, entry)
	if m.latest == nil && len(*list) < cap(*list) {
		m.latest = new(atomic.Uint64)
	}
}

// Handle registers h for all events under the rules of [ServeMux.HandleAny].
func (m *ServeMux) Handle(h Handler) {
	m.HandleAny(h)
}

// HandleAny registers h for whichever fine-grained handler interfaces it
// implements. Pass child providers, binders and finalizers as non-nil
// pointers, even when their event methods have value receivers. This
// includes wrappers that inherit traversal from a *ServeMux or
// *CodeDispatcher. Pass the pointer returned by a built-in constructor.
//
// An unbound mux defers graph validation to [NewRuntime]. A bound mux
// validates before binding or registering any callbacks. Existing [Driver]
// and [Datagrams] services may be shared. Validation panics on the first
// failure with [ErrHandlerBound] for a foreign owner or [ErrInvalidHandlerGraph]
// for a new service or an invalid graph as described by [NewRuntime].
// If several checks would fail, callers must not rely on their order.
func (m *ServeMux) HandleAny(h any) {
	if m.rt != nil {
		if err := m.rt.bindRegistration(h); err != nil {
			panic(err)
		}
	}
	m.beginRegistration()
	addRegistration(m, &m.registered, h)
	if v, ok := h.(AcceptHandler); ok {
		addRegistration(m, &m.onAccept, v.HandleAccept)
	}
	if v, ok := h.(ConnectHandler); ok {
		addRegistration(m, &m.onConnect, v.HandleConnect)
	}
	if v, ok := h.(DataHandler); ok {
		addRegistration(m, &m.onData, v.HandleData)
	}
	if v, ok := h.(WrittenHandler); ok {
		addRegistration(m, &m.onWritten, v.HandleWritten)
	}
	if v, ok := h.(DisconnectHandler); ok {
		addRegistration(m, &m.onDisconnect, v.HandleDisconnect)
	}
	if v, ok := h.(CloseHandler); ok {
		addRegistration(m, &m.onClose, v.HandleClose)
	}
	if v, ok := h.(ListenHandler); ok {
		addRegistration(m, &m.onListen, v.HandleListen)
	}
	if v, ok := h.(TickedHandler); ok {
		addRegistration(m, &m.onTicked, v.HandleTicked)
	}
	if v, ok := h.(ErrorHandler); ok {
		addRegistration(m, &m.onError, v.HandleError)
	}
	if v, ok := h.(StopHandler); ok {
		addRegistration(m, &m.onStop, v.HandleStop)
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
	m.beginRegistration()
	addRegistration(m, &m.onAccept, fn)
}

// OnConnect registers a callback for outbound connection completion events.
func (m *ServeMux) OnConnect(fn func(context.Context, Conn)) {
	m.beginRegistration()
	addRegistration(m, &m.onConnect, fn)
}

// OnData registers a callback for received data events.
func (m *ServeMux) OnData(fn func(context.Context, Conn, []byte)) {
	m.beginRegistration()
	addRegistration(m, &m.onData, fn)
}

// OnWritten registers a callback for completed write events.
func (m *ServeMux) OnWritten(fn func(context.Context, Conn, int)) {
	m.beginRegistration()
	addRegistration(m, &m.onWritten, fn)
}

// OnDisconnect registers a callback for disconnection events.
func (m *ServeMux) OnDisconnect(fn func(context.Context, Conn)) {
	m.beginRegistration()
	addRegistration(m, &m.onDisconnect, fn)
}

// OnClose registers a callback for fd closure events.
func (m *ServeMux) OnClose(fn func(context.Context, int32)) {
	m.beginRegistration()
	addRegistration(m, &m.onClose, fn)
}

// OnListen registers a callback for listener creation events.
func (m *ServeMux) OnListen(fn func(context.Context, Listener)) {
	m.beginRegistration()
	addRegistration(m, &m.onListen, fn)
}

// OnTicked registers a callback for timer tick events.
func (m *ServeMux) OnTicked(fn func(context.Context, int, time.Time) bool) {
	m.beginRegistration()
	addRegistration(m, &m.onTicked, fn)
}

// OnError registers a callback for error events.
func (m *ServeMux) OnError(fn func(context.Context, error)) {
	m.beginRegistration()
	addRegistration(m, &m.onError, fn)
}

// OnStop registers a callback for shutdown events.
func (m *ServeMux) OnStop(fn func(context.Context)) {
	m.beginRegistration()
	addRegistration(m, &m.onStop, fn)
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
