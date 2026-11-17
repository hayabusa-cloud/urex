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

// IdleTimeoutMiddleware creates a [Middleware] that closes connections
// idle for longer than the given duration. It tracks the last activity
// time per connection and checks idle status on each timer tick.
// maxIdle must be positive; IdleTimeoutMiddleware panics otherwise.
// The returned Middleware expects a timer to be registered via
// [Runtime.RegisterTimer] with a tick interval appropriate for the
// desired granularity. If rt is nil during setup, [NewRuntime] binds the
// middleware automatically when the final handler graph is installed.
// Runtime removes idle state when closing starts, independently of disconnect
// or close notification delivery.
func IdleTimeoutMiddleware(maxIdle time.Duration, rt *Runtime) Middleware {
	if maxIdle <= 0 {
		panic("urex: IdleTimeoutMiddleware maxIdle must be positive")
	}
	return func(next Handler) Handler {
		return &idleTimeoutHandler{
			delegatingHandler: delegatingHandler{next: next},
			rt:                newRuntimeRef(rt),
			maxIdle:           maxIdle,
			lastSeen:          make(map[Conn]time.Time),
		}
	}
}

type idleTimeoutHandler struct {
	delegatingHandler
	rt       *runtimeRef
	maxIdle  time.Duration
	lastSeen map[Conn]time.Time
}

func (h *idleTimeoutHandler) touch(conn Conn, at time.Time) {
	h.lastSeen[conn] = at
}

func (h *idleTimeoutHandler) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	h.touch(conn, time.Now())
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *idleTimeoutHandler) HandleConnect(ctx context.Context, conn Conn) {
	h.touch(conn, time.Now())
	h.next.HandleConnect(ctx, conn)
}

func (h *idleTimeoutHandler) HandleData(ctx context.Context, conn Conn, data []byte) {
	h.touch(conn, time.Now())
	h.next.HandleData(ctx, conn, data)
}

func (h *idleTimeoutHandler) HandleWritten(ctx context.Context, conn Conn, n int) {
	h.touch(conn, time.Now())
	h.next.HandleWritten(ctx, conn, n)
}

func (h *idleTimeoutHandler) FinalizeConn(conn Conn) {
	delete(h.lastSeen, conn)
}

func (h *idleTimeoutHandler) HandleDisconnect(ctx context.Context, conn Conn) {
	h.FinalizeConn(conn)
	h.next.HandleDisconnect(ctx, conn)
}

func (h *idleTimeoutHandler) HandleClose(ctx context.Context, fd int32) {
	h.FinalizeConn(Conn(fd))
	h.next.HandleClose(ctx, fd)
}

func (h *idleTimeoutHandler) HandleTicked(ctx context.Context, id int, at time.Time) bool {
	deadline := at.Add(-h.maxIdle)
	for conn, last := range h.lastSeen {
		if last.Before(deadline) {
			h.FinalizeConn(conn)
			closeConn(ctx, h.rt.get(), conn)
		}
	}
	return h.next.HandleTicked(ctx, id, at)
}

func (h *idleTimeoutHandler) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *idleTimeoutHandler) boundRuntime() *Runtime  { return h.rt.get() }
