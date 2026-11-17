// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
)

// MaxConnectionsMiddleware creates a [Middleware] that limits the number
// of concurrent inbound and outbound connections. When the limit is reached,
// new connections are closed immediately. The limit must be positive. If rt
// is nil during setup, [NewRuntime] binds the middleware automatically when
// the final handler graph is installed. Runtime returns admission capacity
// when closing starts, even if disconnect or close notifications are suppressed.
func MaxConnectionsMiddleware(limit int, rt *Runtime) Middleware {
	if limit <= 0 {
		panic("urex: MaxConnectionsMiddleware limit must be positive")
	}
	return func(next Handler) Handler {
		return &maxConnHandler{
			delegatingHandler: delegatingHandler{next: next},
			rt:                newRuntimeRef(rt),
			limit:             limit,
			conns:             make(map[Conn]struct{}),
		}
	}
}

type maxConnHandler struct {
	delegatingHandler
	rt    *runtimeRef
	limit int
	conns map[Conn]struct{}
}

func (h *maxConnHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	if !h.admit(ctx, conn) {
		return
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *maxConnHandler) HandleConnect(ctx context.Context, conn Conn) {
	if !h.admit(ctx, conn) {
		return
	}
	h.next.HandleConnect(ctx, conn)
}

func (h *maxConnHandler) admit(ctx context.Context, conn Conn) bool {
	if _, ok := h.conns[conn]; ok {
		return true
	}
	if len(h.conns) >= h.limit {
		closeConn(ctx, h.rt.get(), conn)
		return false
	}
	h.conns[conn] = struct{}{}
	return true
}

func (h *maxConnHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *maxConnHandler) boundRuntime() *Runtime  { return h.rt.get() }

func (h *maxConnHandler) FinalizeConn(conn Conn) {
	delete(h.conns, conn)
}

func (h *maxConnHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.FinalizeConn(conn)
	h.next.HandleDisconnect(ctx, conn)
}

func (h *maxConnHandler) HandleClose(ctx context.Context, fd int32) {
	h.FinalizeConn(Conn(fd))
	h.next.HandleClose(ctx, fd)
}
