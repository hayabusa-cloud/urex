// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"code.hybscloud.com/cove"
	"code.hybscloud.com/takt"
)

// RuntimeRouteKind identifies the abstract class of a runtime-owned completion
// route in a [RuntimeWorld] snapshot.
type RuntimeRouteKind uint8

const (
	RuntimeRouteAccept RuntimeRouteKind = iota + 1
	RuntimeRouteRecv
	RuntimeRouteSend
	RuntimeRouteConnect
	RuntimeRouteTimerRead
)

// RuntimeRoute is an abstract snapshot of a token route. Only the field named
// by Kind is meaningful: Listener for accept, Conn for recv/send/connect,
// and TimerID for timer reads.
type RuntimeRoute struct {
	Kind     RuntimeRouteKind
	Conn     Conn
	Listener Listener
	TimerID  int

	// ReadBufferRetained records a traced backing witness for a receive route,
	// including after its connection has begun closing.
	ReadBufferRetained bool
}

// RuntimeWorld is an immutable-by-convention snapshot of Runtime state observed
// as a cove world.
//
// SendConns includes a current copied send or a native output record whose
// buffer is still held by the host, including during connection close.
//
// The sets are fresh maps produced by snapshotWorld or by tests. They carry
// abstract runtime facts only: no raw buffers, handler internals, SQE/CQE memory,
// or kernel pointers. RuntimeWorld is for tests and debug verification; it does
// not make Runtime own Kripke proof logic.
type RuntimeWorld struct {
	// Step is an observer-supplied logical trace ordinal for finite
	// verification checks; it is not maintained as Runtime state.
	Step uint64

	OpenConns         map[Conn]struct{}
	ClosingConns      map[Conn]struct{}
	ReadingConns      map[Conn]struct{}
	PendingConns      map[Conn]struct{}
	PendingSubmit     map[Conn]struct{}
	PendingRecv       map[Conn]struct{}
	SendConns         map[Conn]struct{}
	ConnHasReadBuffer map[Conn]struct{}

	Listeners         map[Listener]struct{}
	PendingAccept     map[Listener]struct{}
	Routes            map[takt.Token]RuntimeRoute
	Timers            map[int]struct{}
	PendingTimerReads map[int]struct{}

	// ServiceObligations counts drivers and packet hosts that have not fully
	// retired. It records lifecycle debt, not protocol-internal state.
	ServiceObligations int

	// At most one lifecycle fact is true; all false means unstarted. Stopping
	// means Stop was requested but live routes or backing resources are still
	// retained for settlement.
	Started  bool
	Stopping bool
	Stopped  bool
}

var runtimeWorldPreorder = cove.Preorder[RuntimeWorld](RuntimeWorldExtends)

// RuntimeWorldPreorder returns the conservative runtime-world transition
// relation used for cove Kripke checks in tests and debug verification.
func RuntimeWorldPreorder() cove.Preorder[RuntimeWorld] { return runtimeWorldPreorder }

// RuntimeWorldValid reports whether w is internally consistent.
func RuntimeWorldValid(w RuntimeWorld) bool {
	if w.ServiceObligations < 0 {
		return false
	}
	states := 0
	if w.Started {
		states++
	}
	if w.Stopping {
		states++
	}
	if w.Stopped {
		states++
	}
	if states > 1 {
		return false
	}
	if w.Stopped {
		return w.ServiceObligations == 0 && emptyConns(w.OpenConns) &&
			emptyConns(w.ClosingConns) &&
			emptyConns(w.ReadingConns) &&
			emptyConns(w.PendingConns) &&
			emptyConns(w.PendingSubmit) &&
			emptyConns(w.PendingRecv) &&
			emptyConns(w.SendConns) &&
			emptyConns(w.ConnHasReadBuffer) &&
			emptyListeners(w.Listeners) &&
			emptyListeners(w.PendingAccept) &&
			len(w.Routes) == 0 &&
			len(w.Timers) == 0 &&
			len(w.PendingTimerReads) == 0
	}

	for conn := range w.OpenConns {
		if hasConn(w.ClosingConns, conn) {
			return false
		}
	}
	for conn := range w.ReadingConns {
		if !hasConn(w.OpenConns, conn) && !hasConn(w.ClosingConns, conn) {
			return false
		}
		if hasConn(w.PendingConns, conn) {
			return false
		}
	}
	for conn := range w.PendingConns {
		if !hasConn(w.OpenConns, conn) ||
			hasConn(w.ClosingConns, conn) ||
			hasConn(w.SendConns, conn) ||
			hasConn(w.PendingSubmit, conn) {
			return false
		}
	}
	for conn := range w.PendingSubmit {
		if !hasConn(w.OpenConns, conn) || !hasConn(w.SendConns, conn) {
			return false
		}
	}
	for conn := range w.PendingRecv {
		if !hasConn(w.OpenConns, conn) ||
			hasConn(w.ClosingConns, conn) ||
			hasConn(w.PendingConns, conn) ||
			hasConn(w.ReadingConns, conn) {
			return false
		}
	}
	for conn := range w.SendConns {
		if !hasConn(w.OpenConns, conn) && !hasConn(w.ClosingConns, conn) {
			return false
		}
		if hasConn(w.PendingConns, conn) {
			return false
		}
	}
	for conn := range w.ConnHasReadBuffer {
		if !hasConn(w.OpenConns, conn) {
			return false
		}
	}
	for listener := range w.PendingAccept {
		if !hasListener(w.Listeners, listener) {
			return false
		}
		if hasAcceptRoute(w, listener) {
			return false
		}
	}
	for id := range w.PendingTimerReads {
		if !hasTimer(w.Timers, id) {
			return false
		}
		if hasTimerReadRoute(w, id) {
			return false
		}
	}
	for _, route := range w.Routes {
		if !runtimeRouteValid(w, route) {
			return false
		}
	}
	return true
}

// RuntimeWorldExtends reports whether after is an admissible successor of
// before under the conservative runtime-world relation.
func RuntimeWorldExtends(before, after RuntimeWorld) bool {
	if !RuntimeWorldValid(before) || !RuntimeWorldValid(after) {
		return false
	}
	if after.Step < before.Step {
		return false
	}
	if before.Stopped && !after.Stopped {
		return false
	}
	if before.Stopped {
		return RuntimeWorldValid(after)
	}
	if before.Stopping && !after.Stopping && !after.Stopped {
		return false
	}
	if before.Started && !after.Started && !after.Stopping && !after.Stopped {
		return false
	}
	return true
}

// ExtendsRuntimeWorld reports whether after is an admissible successor runtime
// world for before under [RuntimeWorldPreorder].
func ExtendsRuntimeWorld(before, after RuntimeWorld) bool {
	return runtimeWorldPreorder.Extends(before, after)
}

// ObserveRuntimeWorld creates a cove view over a runtime-world snapshot.
func ObserveRuntimeWorld[A any](world RuntimeWorld, value A) cove.View[RuntimeWorld, A] {
	return cove.Observe(world, value)
}

// ObserveIndexedRuntimeWorld creates an indexed cove view over a runtime-world
// snapshot. The index is finite proof credit for cove step-indexed Kripke
// checks; RuntimeWorld remains an observation-only snapshot, not runtime-owned
// proof state.
func ObserveIndexedRuntimeWorld[A any](world RuntimeWorld, index cove.StepIndex, value A) cove.IndexedView[RuntimeWorld, A] {
	return cove.ObserveIndexed(world, index, value)
}

func (r *Runtime) snapshotWorld() RuntimeWorld {
	w := RuntimeWorld{
		OpenConns:         make(map[Conn]struct{}, len(r.connBufs)),
		ClosingConns:      make(map[Conn]struct{}, len(r.closing)),
		ReadingConns:      make(map[Conn]struct{}, len(r.reading)),
		PendingConns:      make(map[Conn]struct{}, len(r.pendingConns)),
		PendingSubmit:     make(map[Conn]struct{}, len(r.pendingSubmit)),
		PendingRecv:       make(map[Conn]struct{}, len(r.pendingRecv)),
		SendConns:         make(map[Conn]struct{}, len(r.sends)),
		ConnHasReadBuffer: make(map[Conn]struct{}),
		Listeners:         make(map[Listener]struct{}, len(r.listeners)),
		PendingAccept:     make(map[Listener]struct{}, len(r.pendingAccept)),
		Routes:            make(map[takt.Token]RuntimeRoute, r.routes.Len()),
		Timers:            make(map[int]struct{}),
		PendingTimerReads: make(map[int]struct{}, len(r.pendingTimer)),
		Started:           r.ctx != nil && !r.isStopping(),
		Stopping:          r.isStopping() && !r.stopComplete,
		Stopped:           r.stopComplete,
	}
	for _, d := range r.drivers {
		if !d.retired {
			w.ServiceObligations++
		}
	}
	for _, p := range r.datagrams {
		if !p.Retired() {
			w.ServiceObligations++
		}
	}
	for conn, buf := range r.connBufs {
		w.OpenConns[conn] = struct{}{}
		if buf != nil {
			w.ConnHasReadBuffer[conn] = struct{}{}
		}
	}
	for conn := range r.closing {
		w.ClosingConns[conn] = struct{}{}
	}
	for conn := range r.reading {
		w.ReadingConns[conn] = struct{}{}
	}
	for conn := range r.pendingConns {
		w.PendingConns[conn] = struct{}{}
	}
	for conn := range r.pendingSubmit {
		w.PendingSubmit[conn] = struct{}{}
	}
	for conn := range r.pendingRecv {
		w.PendingRecv[conn] = struct{}{}
	}
	for conn, state := range r.sends {
		if state == nil {
			continue
		}
		sending := state.current != nil
		if f := r.opts.Framed; f != nil && !sending {
			c := f.lookup(state.endpoint)
			sending = c != nil && c.head >= 0 && c.records[c.head].host
		}
		if sending {
			w.SendConns[conn] = struct{}{}
		}
	}
	for listener := range r.listeners {
		w.Listeners[listener] = struct{}{}
	}
	for listener := range r.pendingAccept {
		w.PendingAccept[listener] = struct{}{}
	}
	r.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
		if route.kind == runtimeRouteCancel {
			return true
		}
		w.Routes[tok] = r.snapshotRoute(route)
		return true
	})
	if r.timers != nil {
		for id := range r.timers.timers {
			w.Timers[id] = struct{}{}
		}
	}
	for id := range r.pendingTimer {
		w.PendingTimerReads[id] = struct{}{}
	}
	return w
}

func (r *Runtime) snapshotRoute(route runtimeCompletionRoute) RuntimeRoute {
	switch route.kind {
	case runtimeRouteAccept:
		return RuntimeRoute{Kind: RuntimeRouteAccept, Listener: Listener(route.fd)}
	case runtimeRouteRecv:
		return RuntimeRoute{Kind: RuntimeRouteRecv, Conn: Conn(route.fd), ReadBufferRetained: route.readBuffer != nil}
	case runtimeRouteSend:
		return RuntimeRoute{Kind: RuntimeRouteSend, Conn: Conn(route.fd)}
	case runtimeRouteConnect:
		return RuntimeRoute{Kind: RuntimeRouteConnect, Conn: Conn(route.fd)}
	case runtimeRouteTimerRead:
		if r.timers != nil {
			if entry := r.timers.findByFD(route.fd); entry != nil {
				return RuntimeRoute{Kind: RuntimeRouteTimerRead, TimerID: entry.id}
			}
		}
		return RuntimeRoute{Kind: RuntimeRouteTimerRead}
	default:
		return RuntimeRoute{}
	}
}

func runtimeRouteValid(w RuntimeWorld, route RuntimeRoute) bool {
	switch route.Kind {
	case RuntimeRouteAccept:
		return hasListener(w.Listeners, route.Listener)
	case RuntimeRouteRecv:
		return hasConn(w.ReadingConns, route.Conn) && route.ReadBufferRetained
	case RuntimeRouteSend:
		return hasConn(w.SendConns, route.Conn)
	case RuntimeRouteConnect:
		return hasConn(w.PendingConns, route.Conn) ||
			hasConn(w.ClosingConns, route.Conn)
	case RuntimeRouteTimerRead:
		return hasTimer(w.Timers, route.TimerID)
	default:
		return false
	}
}

func hasConn(set map[Conn]struct{}, conn Conn) bool {
	_, ok := set[conn]
	return ok
}

func hasListener(set map[Listener]struct{}, listener Listener) bool {
	_, ok := set[listener]
	return ok
}

func hasTimer(set map[int]struct{}, id int) bool {
	_, ok := set[id]
	return ok
}

func emptyConns(set map[Conn]struct{}) bool { return len(set) == 0 }

func emptyListeners(set map[Listener]struct{}) bool { return len(set) == 0 }

func hasAcceptRoute(w RuntimeWorld, listener Listener) bool {
	for _, route := range w.Routes {
		if route.Kind == RuntimeRouteAccept && route.Listener == listener {
			return true
		}
	}
	return false
}

func hasTimerReadRoute(w RuntimeWorld, id int) bool {
	for _, route := range w.Routes {
		if route.Kind == RuntimeRouteTimerRead && route.TimerID == id {
			return true
		}
	}
	return false
}
