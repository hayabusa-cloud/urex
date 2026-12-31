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
// manages a [Participants] collection. Within one runtime, the first path
// to this collection on each accept calls newState and adds the result if
// the connection is still live. Each live path forwards the accept. Later
// paths do not recreate a participant removed by an earlier handler.
//
// The runtime removes membership when closing starts, even if notifications
// are suppressed. A later close notification cannot remove a replacement
// on the same descriptor.
// Standalone handlers call newState on each accept delivery and remove
// membership on disconnect or close. Removal preserves [Participant] values
// already borrowed by the active callback.
func ConnectionTrackingMiddleware[T any](newState func(Conn) T) (Middleware, *Participants[T]) {
	ps := NewParticipants[T]()
	mw := func(next Handler) Handler {
		return &trackingHandler[T]{
			connMiddleware: newConnMiddleware(next, nil),
			ps:             ps,
			newState:       newState,
		}
	}
	return mw, ps
}

type trackingHandler[T any] struct {
	connMiddleware
	ps        *Participants[T]
	newState  func(Conn) T
	visits    acceptVisits
	secondary bool
}

func (h *trackingHandler[T]) bindRuntime(rt *Runtime) {
	h.connMiddleware.bindRuntime(rt)
	// Each runtime shares one visit set across all paths to this collection,
	// including paths added to a mux after startup.
	if rt.trackingVisits == nil {
		rt.trackingVisits = make(map[any]acceptVisits)
	}
	h.visits, h.secondary = rt.trackingVisits[h.ps]
	if !h.secondary {
		h.visits = make(acceptVisits)
		rt.trackingVisits[h.ps] = h.visits
	}
}

func (h *trackingHandler[T]) HandleAccept(ctx context.Context, conn Conn, listener Listener) {
	admission := borrowAdmission(h.rt.get(), conn)
	if !admission.live() {
		return
	}
	if h.visits == nil || h.visits.first(conn) {
		state := h.newState(conn)
		if !admission.live() {
			return
		}
		h.ps.Add(conn, state)
	}
	h.next.HandleAccept(ctx, conn, listener)
}

func (h *trackingHandler[T]) FinalizeConn(conn Conn) {
	if h.secondary {
		return
	}
	delete(h.visits, conn)
	h.ps.Remove(conn)
}

func (h *trackingHandler[T]) HandleDisconnect(ctx context.Context, conn Conn) {
	if !h.registered {
		h.FinalizeConn(conn)
	}
	h.next.HandleDisconnect(ctx, conn)
}

func (h *trackingHandler[T]) HandleClose(ctx context.Context, fd int32) {
	if !h.registered {
		h.FinalizeConn(Conn(fd))
	}
	h.next.HandleClose(ctx, fd)
}
