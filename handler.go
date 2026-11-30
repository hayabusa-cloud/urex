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

// AcceptHandler handles new connection acceptance.
// The connection is established before HandleAccept; the callback may call
// [Runtime.Send].
// A callback may close it, so returning does not guarantee it remains open.
type AcceptHandler interface {
	HandleAccept(ctx context.Context, conn Conn, listener Listener)
}

// ConnectHandler handles successful outbound connection completion.
// The pending state is cleared before HandleConnect is invoked, so the callback
// may call [Runtime.Send]. A callback may close the connection; returning does
// not guarantee it remains open.
type ConnectHandler interface {
	HandleConnect(ctx context.Context, conn Conn)
}

// DataHandler handles received data on a connection.
// HandleData borrows exactly the received bytes. Length and capacity both end
// at the completed byte count. The view is valid only during the callback.
type DataHandler interface {
	HandleData(ctx context.Context, conn Conn, data []byte)
}

// WrittenHandler handles completed write operations.
type WrittenHandler interface {
	HandleWritten(ctx context.Context, conn Conn, n int)
}

// DisconnectHandler handles connection disconnection.
// New sends are already rejected when HandleDisconnect is invoked. Kernel
// operations may still be settling; this event does not authorize fd teardown
// or release of their backing storage.
// Caller must not use Conn after HandleDisconnect returns.
type DisconnectHandler interface {
	HandleDisconnect(ctx context.Context, conn Conn)
}

// CloseHandler handles notification after a connection's targets have settled
// and Runtime has closed its descriptor. The fd identifies the retired
// connection; it is not an open handle and must not be used for I/O or closed
// again, because the kernel may already have reused its integer value.
type CloseHandler interface {
	HandleClose(ctx context.Context, fd int32)
}

// ListenHandler handles successful listener creation.
// [Runtime.Listen] and [Runtime.ListenFD] invoke it synchronously after accept
// setup succeeds, using context.Background before [Runtime.Start].
type ListenHandler interface {
	HandleListen(ctx context.Context, listener Listener)
}

// TickedHandler handles periodic timer ticks.
// Returning false signals the event loop to stop the associated timer.
type TickedHandler interface {
	HandleTicked(ctx context.Context, id int, at time.Time) bool
}

// ErrorHandler handles runtime errors. HandleError receives the cause. Connection
// lifecycle callbacks identify the affected Conn. On an established connection
// with the default raw handler, a terminal I/O error is reported before
// disconnection. A [Runtime.Send] to that connection can still be accepted
// during HandleError. With a bound policy, terminal I/O failure stops ordinary
// endpoint admission before HandleError.
type ErrorHandler interface {
	HandleError(ctx context.Context, err error)
}

// StopHandler handles shutdown notification after runtime-owned routes,
// connections, listeners, and timers have retired. Runtime invokes its cancel
// function and stops the ring after HandleStop returns; the supplied context
// may already be canceled. The notification alone does not establish terminal
// shutdown completion.
type StopHandler interface {
	HandleStop(ctx context.Context)
}

// Handler is the composite event handler interface.
// Embed [NoopHandler] to satisfy unused methods.
// Handlers are invoked on the event loop goroutine only; not safe for
// concurrent use from other goroutines. Caller must not use Conn after
// HandleDisconnect or HandleClose returns.
type Handler interface {
	AcceptHandler
	ConnectHandler
	DataHandler
	WrittenHandler
	DisconnectHandler
	CloseHandler
	ListenHandler
	TickedHandler
	ErrorHandler
	StopHandler
}

// NoopHandler implements [Handler] with no-op methods.
// Embed it to provide default behavior for unused events.
type NoopHandler struct{}

// HandleAccept ignores accepted connections.
func (NoopHandler) HandleAccept(context.Context, Conn, Listener) {}

// HandleConnect ignores outbound connection completions.
func (NoopHandler) HandleConnect(context.Context, Conn) {}

// HandleData ignores received data.
func (NoopHandler) HandleData(context.Context, Conn, []byte) {}

// HandleWritten ignores write completions.
func (NoopHandler) HandleWritten(context.Context, Conn, int) {}

// HandleDisconnect ignores disconnect notifications.
func (NoopHandler) HandleDisconnect(context.Context, Conn) {}

// HandleClose ignores close completions.
func (NoopHandler) HandleClose(context.Context, int32) {}

// HandleListen ignores listener creation notifications.
func (NoopHandler) HandleListen(context.Context, Listener) {}

// HandleTicked ignores timer ticks and keeps the timer active.
func (NoopHandler) HandleTicked(context.Context, int, time.Time) bool { return true }

// HandleError ignores runtime errors.
func (NoopHandler) HandleError(context.Context, error) {}

// HandleStop ignores shutdown notifications.
func (NoopHandler) HandleStop(context.Context) {}

var _ Handler = NoopHandler{}

// delegatingHandler delegates all Handler methods to next.
// Middleware handler structs embed it instead of NoopHandler + next
// to eliminate pure-delegation boilerplate. Override only the methods
// the middleware intercepts; inherited methods forward automatically.
type delegatingHandler struct {
	next Handler
}

func (d delegatingHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	d.next.HandleAccept(ctx, conn, listener)
}

func (d delegatingHandler) HandleConnect(ctx context.Context, conn Conn) {
	d.next.HandleConnect(ctx, conn)
}

func (d delegatingHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	d.next.HandleData(ctx, conn, data)
}

func (d delegatingHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	d.next.HandleWritten(ctx, conn, n)
}

func (d delegatingHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	d.next.HandleDisconnect(ctx, conn)
}

func (d delegatingHandler) HandleClose(ctx context.Context, fd int32) {
	d.next.HandleClose(ctx, fd)
}

func (d delegatingHandler) HandleListen(ctx context.Context, listener Listener) {
	d.next.HandleListen(ctx, listener)
}

func (d delegatingHandler) HandleTicked(ctx context.Context, id int, at time.Time) bool {
	return d.next.HandleTicked(ctx, id, at)
}

func (d delegatingHandler) HandleError(ctx context.Context, err error) {
	d.next.HandleError(ctx, err)
}

func (d delegatingHandler) HandleStop(ctx context.Context) {
	d.next.HandleStop(ctx)
}

var _ Handler = delegatingHandler{}

// runtimeChildren exposes the wrapped downstream handler so the runtime
// graph walker can recurse uniformly. All wrapper handlers that embed
// [delegatingHandler] inherit this implementation; containers with
// multiple children override it (see [combinedHandler], [ServeMux],
// [CodeDispatcher], [effMiddlewareHandler]).
func (d delegatingHandler) runtimeChildren() []any {
	return []any{d.next}
}

// CombineHandlers returns a [Handler] that invokes handlers sequentially on
// each event. Accept, connect, data, and written dispatch stops if an earlier
// handler closes the connection, including when its descriptor is reused.
// Disconnect and close events reach every handler. These lifetime checks apply
// when bound to a runtime. For HandleTicked, results are AND-combined: the timer
// continues only if every handler returns true.
//
// The returned handler does not allocate per event; the handler slice is
// captured at creation time.
func CombineHandlers(handlers ...Handler) Handler {
	switch len(handlers) {
	case 0:
		return NoopHandler{}
	case 1:
		return handlers[0]
	}
	combined := make([]Handler, len(handlers))
	copy(combined, handlers)
	return &combinedHandler{handlers: combined}
}

type combinedHandler struct {
	NoopHandler
	rt       runtimeRef
	handlers []Handler
}

func (c *combinedHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	admission := connAdmission(c.rt.get(), conn)
	for _, h := range c.handlers {
		h.HandleAccept(ctx, conn, listener)
		if !connDispatchContinues(c.rt.get(), conn, admission) {
			return
		}
	}
}

func (c *combinedHandler) HandleConnect(ctx context.Context, conn Conn) {
	admission := connAdmission(c.rt.get(), conn)
	for _, h := range c.handlers {
		h.HandleConnect(ctx, conn)
		if !connDispatchContinues(c.rt.get(), conn, admission) {
			return
		}
	}
}

func (c *combinedHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	admission := connAdmission(c.rt.get(), conn)
	for _, h := range c.handlers {
		h.HandleData(ctx, conn, data)
		if !connDispatchContinues(c.rt.get(), conn, admission) {
			return
		}
	}
}

func (c *combinedHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	admission := connAdmission(c.rt.get(), conn)
	for _, h := range c.handlers {
		h.HandleWritten(ctx, conn, n)
		if !connDispatchContinues(c.rt.get(), conn, admission) {
			return
		}
	}
}

func (c *combinedHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	for _, h := range c.handlers {
		h.HandleDisconnect(ctx, conn)
	}
}

func (c *combinedHandler) HandleClose(ctx context.Context, fd int32) {
	for _, h := range c.handlers {
		h.HandleClose(ctx, fd)
	}
}

func (c *combinedHandler) HandleListen(ctx context.Context, listener Listener) {
	for _, h := range c.handlers {
		h.HandleListen(ctx, listener)
	}
}

func (c *combinedHandler) HandleTicked(ctx context.Context, id int, at time.Time) bool {
	cont := true
	for _, h := range c.handlers {
		if !h.HandleTicked(ctx, id, at) {
			cont = false
		}
	}
	return cont
}

func (c *combinedHandler) HandleError(ctx context.Context, err error) {
	for _, h := range c.handlers {
		h.HandleError(ctx, err)
	}
}

func (c *combinedHandler) HandleStop(ctx context.Context) {
	for _, h := range c.handlers {
		h.HandleStop(ctx)
	}
}

func (c *combinedHandler) bindRuntime(rt *Runtime) { c.rt.bindRuntime(rt) }
func (c *combinedHandler) boundRuntime() *Runtime  { return c.rt.get() }

func (c *combinedHandler) runtimeChildren() []any {
	out := make([]any, len(c.handlers))
	for i, h := range c.handlers {
		out[i] = h
	}
	return out
}
