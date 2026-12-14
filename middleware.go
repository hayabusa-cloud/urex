// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"slices"
	"time"
)

// Middleware wraps a [Handler], adding cross-cutting behavior.
// The wrapped handler is called next; the middleware may inspect, modify,
// or suppress events before and after delegation.
// Middleware must not retain references to buffers beyond the handler call.
// Wrappers that own copied connection state can implement [ConnFinalizer] to
// retire it independently of optional event delivery. Custom containers expose
// their children through [RuntimeChildrenProvider].
//
// Event-specific constructors such as [DataMiddleware] receive the raw
// downstream handler as next. The Middleware type does not restrict how often
// next may be called or prevent a wrapper from retaining it. A wrapper has
// shallow-handler correspondence only when it invokes next at most once per
// event, does not retain next, and ends local processing when it suppresses an
// event.
//
// Middleware supports ordered, non-commutative algebraic composition via
// [Middleware.Left] and [Middleware.Right].
type Middleware func(next Handler) Handler

// MiddlewareIdentity is the identity middleware. It returns the handler unchanged.
// It is the neutral element for [Middleware.Left] and [Middleware.Right]:
//
//	MiddlewareIdentity.Left(m)  ≡ m
//	m.Left(MiddlewareIdentity)  ≡ m
var MiddlewareIdentity Middleware = func(next Handler) Handler { return next }

// Left composes m with inner so that m is the outermost layer:
//
//	m.Left(inner)(h) ≡ m(inner(h))
//
// This is left-to-right wrapping order: m executes before inner.
func (m Middleware) Left(inner Middleware) Middleware {
	return func(next Handler) Handler {
		return m(inner(next))
	}
}

// Right composes m with outer so that outer is the outermost layer:
//
//	m.Right(outer)(h) ≡ outer(m(h))
//
// This is right-to-left wrapping order: outer executes before m.
func (m Middleware) Right(outer Middleware) Middleware {
	return func(next Handler) Handler {
		return outer(m(next))
	}
}

// Apply wraps h from last to first, so the first middleware is outermost.
// Replacing entries in mws during construction does not change this chain.
func Apply(h Handler, mws ...Middleware) Handler {
	if len(mws) == 0 {
		return h
	}
	last := len(mws) - 1
	outer := make([]Middleware, last)
	copy(outer, mws)
	return wrapHandler(mws[last](h), outer)
}

func wrapHandler(h Handler, layers []Middleware) Handler {
	for _, layer := range slices.Backward(layers) {
		h = layer(h)
	}
	return h
}

// Chain composes multiple middlewares into a single [Middleware].
// It captures the middleware values now and calls them on each installation.
// The first middleware is outermost.
// Equivalent to folding with [Middleware.Left]:
//
//	Chain(a, b, c) ≡ a.Left(b).Left(c)
func Chain(mws ...Middleware) Middleware {
	layers := slices.Clone(mws)
	return func(next Handler) Handler {
		return wrapHandler(next, layers)
	}
}

// A custom option can reuse the caller's slice. Save the pending options
// before calling the first one.
func applyOptions[O any](opts []O, apply func(O)) {
	if len(opts) == 0 {
		return
	}
	rest := make([]O, len(opts)-1)
	copy(rest, opts[1:])
	apply(opts[0])
	for _, opt := range rest {
		apply(opt)
	}
}

// handlerFunc is a full Handler backed by individual function fields.
// nil fields delegate to an embedded next Handler.
type handlerFunc struct {
	delegatingHandler
	accept      func(context.Context, Conn, Listener)
	connect     func(context.Context, Conn)
	data        func(context.Context, Conn, []byte)
	written     func(context.Context, Conn, int)
	disconnect  func(context.Context, Conn)
	closefd     func(context.Context, int32)
	listen      func(context.Context, Listener)
	ticked      func(context.Context, int, time.Time) bool
	handleError func(context.Context, error)
	stop        func(context.Context)
}

func (h *handlerFunc) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	if h.accept != nil {
		h.accept(ctx, conn, listener)
		return
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *handlerFunc) HandleConnect(ctx context.Context, conn Conn) {
	if h.connect != nil {
		h.connect(ctx, conn)
		return
	}
	h.next.HandleConnect(ctx, conn)
}

func (h *handlerFunc) HandleData(ctx context.Context, conn Conn, data []byte) {
	if h.data != nil {
		h.data(ctx, conn, data)
		return
	}
	h.next.HandleData(ctx, conn, data)
}

func (h *handlerFunc) HandleWritten(ctx context.Context, conn Conn, n int) {
	if h.written != nil {
		h.written(ctx, conn, n)
		return
	}
	h.next.HandleWritten(ctx, conn, n)
}

func (h *handlerFunc) HandleDisconnect(ctx context.Context, conn Conn) {
	if h.disconnect != nil {
		h.disconnect(ctx, conn)
		return
	}
	h.next.HandleDisconnect(ctx, conn)
}

func (h *handlerFunc) HandleClose(ctx context.Context, fd int32) {
	if h.closefd != nil {
		h.closefd(ctx, fd)
		return
	}
	h.next.HandleClose(ctx, fd)
}

func (h *handlerFunc) HandleListen(ctx context.Context, listener Listener) {
	if h.listen != nil {
		h.listen(ctx, listener)
		return
	}
	h.next.HandleListen(ctx, listener)
}

func (h *handlerFunc) HandleTicked(ctx context.Context, id int, at time.Time) bool {
	if h.ticked != nil {
		return h.ticked(ctx, id, at)
	}
	return h.next.HandleTicked(ctx, id, at)
}

func (h *handlerFunc) HandleError(ctx context.Context, err error) {
	if h.handleError != nil {
		h.handleError(ctx, err)
		return
	}
	h.next.HandleError(ctx, err)
}

func (h *handlerFunc) HandleStop(ctx context.Context) {
	if h.stop != nil {
		h.stop(ctx)
		return
	}
	h.next.HandleStop(ctx)
}

// AcceptMiddleware creates a [Middleware] that intercepts accept events.
// Only the provided function field is intercepted; all other events pass
// through to the next handler unchanged.
//
// Example logging every accept:
//
//	mw := urex.AcceptMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, urex.Listener) {
//	    return func(ctx context.Context, conn urex.Conn, listener urex.Listener) {
//	        log.Println("accepted", conn.Fd())
//	        next.HandleAccept(ctx, conn, listener)
//	    }
//	})
func AcceptMiddleware(wrap func(next Handler) func(context.Context, Conn, Listener)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, accept: wrap(next)}
	}
}

// DataMiddleware creates a [Middleware] that intercepts data events.
func DataMiddleware(wrap func(next Handler) func(context.Context, Conn, []byte)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, data: wrap(next)}
	}
}

// ErrorMiddleware creates a [Middleware] that intercepts error events.
func ErrorMiddleware(wrap func(next Handler) func(context.Context, error)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, handleError: wrap(next)}
	}
}

// ConnectMiddleware creates a [Middleware] that intercepts outbound connection events.
func ConnectMiddleware(wrap func(next Handler) func(context.Context, Conn)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, connect: wrap(next)}
	}
}

// WrittenMiddleware creates a [Middleware] that intercepts write completion events.
// If every path skips the waiting [EffHandler], the runtime discards that
// effect wait and closes the original connection when written delivery ends.
// A public [Runtime.Send] has no such waiter.
func WrittenMiddleware(wrap func(next Handler) func(context.Context, Conn, int)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, written: wrap(next)}
	}
}

// DisconnectMiddleware creates a [Middleware] that intercepts disconnection events.
func DisconnectMiddleware(wrap func(next Handler) func(context.Context, Conn)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, disconnect: wrap(next)}
	}
}

// CloseMiddleware creates a [Middleware] that intercepts fd closure events.
func CloseMiddleware(wrap func(next Handler) func(context.Context, int32)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, closefd: wrap(next)}
	}
}

// ListenMiddleware creates a [Middleware] that intercepts listener creation events.
func ListenMiddleware(wrap func(next Handler) func(context.Context, Listener)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, listen: wrap(next)}
	}
}

// TickedMiddleware creates a [Middleware] that intercepts timer tick events.
func TickedMiddleware(wrap func(next Handler) func(context.Context, int, time.Time) bool) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, ticked: wrap(next)}
	}
}

// StopMiddleware creates a [Middleware] that intercepts shutdown events.
func StopMiddleware(wrap func(next Handler) func(context.Context)) Middleware {
	return func(next Handler) Handler {
		return &handlerFunc{delegatingHandler: delegatingHandler{next: next}, stop: wrap(next)}
	}
}
