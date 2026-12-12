// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"errors"
	"math"
	"sync/atomic"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex/lobby"
)

var (
	// ErrSession reports a stale, ungranted or sealed association.
	ErrSession = errors.New("bridge: invalid session")
	// ErrPending reports a different request before the previous answer settled.
	ErrPending = errors.New("bridge: request outstanding")
	// ErrExhausted reports a permanent shortage of identities or positions
	// for this operation. Already admitted sessions can still retire.
	ErrExhausted = errors.New("bridge: identity exhausted")
)

type phase uint8

const (
	vacant phase = iota
	claiming
	granted
	refused
	retiring
)

type slot struct {
	generation uint64
	pending    credit
	phase      phase
}

// Credits index exchanges from one. Zero means no exchange.
type credit uint32

// The origin binds one exchange before publishing a claim or command.
// The owner writes only answer. The origin alone manages the links.
type exchange struct {
	player     lobby.Player
	request    lobby.Request
	answer     lobby.Decision
	prev, next credit // Free stack uses next. Ready replies form a ring.
}

// Origin belongs to one event loop. Retire may run during an offer, including
// from a connection finalizer. Do not reenter Step or copy an Origin.
type Origin struct {
	// [observed, answered) holds replies and [answered, published) holds
	// requests. Only the origin publishes and only the owner answers.
	published, answered   atomic.Uint64
	observed              uint64
	order                 []ticket
	notify                chan<- struct{}
	slots                 []slot
	vacancies             vacancies
	exchanges             []exchange
	start                 uint32
	free, ready, offering credit
	through               credit // Last reply still due a turn in this pass.
	sealed                bool
	grants                uint64 // Granted sessions still to retire.
	provisional           uint64 // Claims awaiting an answer or early retirement.
}

// Capacity is the maximum number of concurrent slot lifetimes.
func (o *Origin) Capacity() int { return len(o.slots) }

func (o *Origin) session(i uint32) lobby.Session {
	return lobby.Session{Slot: o.start + i, Generation: o.slots[i].generation}
}

func (o *Origin) lookup(s lobby.Session) *slot {
	i := s.Slot - o.start
	if int(i) >= len(o.slots) {
		return nil
	}
	a := &o.slots[i]
	if a.generation != s.Generation || a.phase == vacant {
		return nil
	}
	return a
}

func (o *Origin) publish(s lobby.Session, k kind) {
	// Each outstanding ticket has its own charge, including this one.
	// The next index is therefore free even if the owner has stalled.
	n := o.published.Load()
	o.order[n%uint64(len(o.order))] = ticket{slot: s.Slot - o.start, kind: k}
	o.published.Store(n + 1)
	select {
	case o.notify <- struct{}{}:
	default:
	}
}

func (o *Origin) available(cost uint64) error {
	if o.sealed {
		return ErrSession
	}
	// Each publication also funds its return. A refusal can free a
	// provisional reservation only before we send the retirement.
	left := math.MaxUint64 - o.published.Load() - o.grants
	if left < cost {
		return ErrExhausted
	}
	if left-cost < o.provisional || o.free == 0 {
		return iox.ErrWouldBlock
	}
	return nil
}

func (o *Origin) exchange(id credit) *exchange { return &o.exchanges[id-1] }

func (o *Origin) reserve(a *slot) *exchange {
	a.pending = o.free
	e := o.exchange(a.pending)
	o.free, e.next = e.next, 0
	return e
}

// Claim publishes a fresh claim. Sequence zero in the offer is its answer.
// No session or credit is acquired on error.
func (o *Origin) Claim(player lobby.Player) (lobby.Session, error) {
	if player == 0 {
		return lobby.Session{}, ErrSession
	}
	if err := o.available(2); err != nil {
		return lobby.Session{}, err
	}
	i, ok := o.vacancies.take()
	if !ok {
		return lobby.Session{}, iox.ErrWouldBlock
	}
	// Every generation consumed a publication. The position budget above
	// therefore also guarantees a fresh generation for this slot.
	a := &o.slots[i]
	a.generation++
	a.phase = claiming
	s := o.session(i)
	o.reserve(a).player = player
	o.provisional++
	o.publish(s, claim)
	return s, nil
}

// Submit coalesces an identical outstanding request. A refusal publishes
// nothing. Only an owner decision can consume a sequence number.
func (o *Origin) Submit(s lobby.Session, q lobby.Request) error {
	a := o.lookup(s)
	if o.sealed || a == nil || a.phase != granted || !q.Valid() {
		return ErrSession
	}
	if a.pending != 0 {
		if o.exchange(a.pending).request == q {
			return nil
		}
		return ErrPending
	}
	if err := o.available(1); err != nil {
		return err
	}
	o.reserve(a).request = q
	o.publish(s, command)
	return nil
}

// Retire seals the association immediately. Even an unanswered claim can
// require retirement. The slot stays charged through an active offer.
func (o *Origin) Retire(s lobby.Session) {
	a := o.lookup(s)
	if a == nil || a.phase == retiring {
		return
	}
	if a.phase == refused {
		a.phase = vacant
	} else {
		if a.phase == granted {
			o.grants--
		} else {
			o.provisional--
		}
		a.phase = retiring
		o.publish(s, retire)
	}
	if id := a.pending; id != 0 && id != o.offering && o.exchange(id).prev != 0 {
		o.discharge(a)
	}
}

func (o *Origin) park(id credit) {
	e := o.exchange(id)
	o.through = id
	if o.ready == 0 {
		e.prev, e.next = id, id
		o.ready = id
		return
	}
	first := o.exchange(o.ready)
	e.prev, e.next = first.prev, o.ready
	o.exchange(first.prev).next = id
	first.prev = id
}

// The turns still due form a prefix of the ring. Retire can remove its
// last credit during another offer. Move the marker before unlinking it.
func (o *Origin) finishTurn(id credit) {
	if o.through != id {
		return
	}
	if o.ready == id {
		o.through = 0
	} else {
		o.through = o.exchange(id).prev
	}
}

func (o *Origin) discharge(a *slot) {
	id := a.pending
	e := o.exchange(id)
	if e.prev != 0 {
		o.finishTurn(id)
		if e.next == id {
			o.ready = 0
		} else {
			o.exchange(e.prev).next = e.next
			o.exchange(e.next).prev = e.prev
			if o.ready == id {
				o.ready = e.next
			}
		}
	}
	// A refused claim can retire inside its own offer. Only now has the
	// callback returned the last borrow of that slot.
	if a.phase == vacant {
		o.vacancies.set(e.answer.Session.Slot-o.start, true)
	}
	*e = exchange{next: o.free}
	o.free, a.pending = id, 0
}

func (o *Origin) receive() bool {
	n := o.observed
	if n == o.answered.Load() {
		return false
	}
	item := o.order[n%uint64(len(o.order))]
	o.observed = n + 1
	a := &o.slots[item.slot]
	if item.kind == retire {
		a.phase = vacant
		o.vacancies.set(item.slot, true)
	} else if a.phase == retiring {
		o.discharge(a)
	} else {
		o.park(a.pending)
		if item.kind == claim {
			o.provisional--
			if o.exchange(a.pending).answer.Result == lobby.OK {
				a.phase = granted
				o.grants++
			} else {
				a.phase = refused
			}
		}
	}
	return true
}

// Step drains at most one return and offers the oldest ready answer, if any.
// The callback returns true after taking independent custody or discarding it.
// A refusal moves it to the back unless Retire ran. While it stays ready,
// at most depth-1 other offers can precede its next turn.
//
// Step reports progress only for a drained return or a settled offer.
// Use Runnable to decide whether to continue immediately. Calling Step
// after a completed pass gives each remaining reply another turn.
func (o *Origin) Step(offer func(lobby.Decision) bool) bool {
	received := o.receive()
	id := o.ready
	if id == 0 {
		return received
	}
	e := o.exchange(id)
	if o.through == 0 {
		o.through = e.prev
	}
	a := &o.slots[e.answer.Session.Slot-o.start]
	// Keep the head linked and charged. Retire can remove other answers
	// during the callback, so read the successor only after it returns.
	o.offering = id
	taken := offer(e.answer)
	o.offering = 0
	if !taken && (a.phase == granted || a.phase == refused) {
		o.finishTurn(id)
		o.ready = e.next
		return received
	}
	if a.phase == refused {
		a.phase = vacant
	}
	o.discharge(a)
	return true
}

// Recheck gives every ready reply a turn, including those already tried
// in this pass. Call between steps when output capacity may have changed.
func (o *Origin) Recheck() {
	if o.ready != 0 {
		o.through = o.exchange(o.ready).prev
	}
}

// Runnable reports an unread return or a reply still due a turn.
// If false while Pending, arrange a later wake. The owner can publish
// another return immediately after this check.
func (o *Origin) Runnable() bool { return o.through != 0 || o.observed != o.answered.Load() }

// Seal stops new work while permitting accepted requests to finish.
func (o *Origin) Seal() { o.sealed = true }

// Stop seals and retires every slot. Continue calling Step until Settled.
func (o *Origin) Stop() {
	o.Seal()
	for i := range o.slots {
		o.Retire(o.session(uint32(i)))
	}
}

// Settled reports whether every session has retired and all work has returned.
func (o *Origin) Settled() bool { return o.grants == 0 && !o.Pending() }

// Pending reports whether Step needs a future wake even without new input.
// Every outstanding item is either an unobserved ticket or a ready answer.
// An idle grant keeps Settled false without making Pending true.
func (o *Origin) Pending() bool { return o.ready != 0 || o.observed != o.published.Load() }
