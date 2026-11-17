// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
)

// ConnectionTrackingMiddleware creates a [Middleware] that automatically
// manages a [Participants] collection. On accept, a new participant is
// added with the result of newState. On disconnect or close, the participant
// is removed. The [Participants] instance is returned for external queries.
// When bound to a Runtime, membership is removed as closing starts even if
// notifications are suppressed. Removal preserves Participant values already
// borrowed by the active callback.
func ConnectionTrackingMiddleware[T any](newState func(Conn) T) (Middleware, *Participants[T]) {
	ps := NewParticipants[T]()
	mw := func(next Handler) Handler {
		return &trackingHandler[T]{
			delegatingHandler: delegatingHandler{next: next},
			rt:                newRuntimeRef(nil),
			ps:                ps,
			newState:          newState,
		}
	}
	return mw, ps
}

type trackingHandler[T any] struct {
	delegatingHandler
	rt       *runtimeRef
	ps       *Participants[T]
	newState func(Conn) T
}

func (h *trackingHandler[T]) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	admission := connAdmission(h.rt.get(), conn)
	state := h.newState(conn)
	if !connDispatchContinues(h.rt.get(), conn, admission) {
		return
	}
	h.ps.Add(conn, state)
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *trackingHandler[T]) bindRuntime(rt *Runtime) { h.rt.bindRuntime(rt) }
func (h *trackingHandler[T]) boundRuntime() *Runtime  { return h.rt.get() }

func (h *trackingHandler[T]) FinalizeConn(conn Conn) {
	h.ps.Remove(conn)
}

func (h *trackingHandler[T]) HandleDisconnect(ctx context.Context, conn Conn) {
	h.FinalizeConn(conn)
	h.next.HandleDisconnect(ctx, conn)
}

func (h *trackingHandler[T]) HandleClose(ctx context.Context, fd int32) {
	h.FinalizeConn(Conn(fd))
	h.next.HandleClose(ctx, fd)
}
