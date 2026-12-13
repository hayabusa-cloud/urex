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

// Origin belongs to one event loop. Retire may run during an offer, including
// from a connection finalizer. Do not reenter either step or copy an Origin.
type Origin struct {
	// [observed, answered) holds replies and [answered, published) holds
	// requests. Only the origin publishes and only the owner answers.
	published, answered   atomic.Uint64
	observed              uint64
	order                 ticketOrder
	word                  *arrivalWord
	slots                 []slot
	index                 slotIndex
	exchanges             []exchange
	start                 uint32
	free, ready, offering credit
	through               credit // Last reply still due a turn in this pass.
	sealed                bool
	shift                 uint8
	pass                  int // 1 through depth+1. Zero marks a fresh turn.

	// The counts cover disjoint slot phases and each fits in 32 bits.
	grants      uint32 // Granted sessions still to retire.
	provisional uint32 // Claims awaiting an answer or early retirement.
}

// Capacity is the maximum number of concurrent slot lifetimes. Each origin
// owns that many consecutive session slots. Reuse changes the generation.
func (o *Origin) Capacity() int { return len(o.slots) }

// Depth is the maximum number of outstanding claims and commands combined.
// Each occupies one exchange until its answer settles. Retirement is separate.
func (o *Origin) Depth() int { return len(o.exchanges) }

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

func (o *Origin) post(id credit) {
	n := o.published.Load()
	o.order.put(n, uint64(id-1))
	o.publish(n + 1)
}

func (o *Origin) publish(end uint64) {
	o.published.Store(end)
	o.announce()
	select {
	case o.word.notify <- struct{}{}:
	default:
	}
}

func (o *Origin) available(cost uint64) error {
	if o.sealed {
		return ErrSession
	}
	// Each publication also funds its return. A refusal can free a
	// provisional reservation only before we send the retirement.
	left := math.MaxUint64 - o.published.Load() - uint64(o.grants)
	if left < cost {
		return ErrExhausted
	}
	if left-cost < uint64(o.provisional) || o.free == 0 {
		return iox.ErrWouldBlock
	}
	return nil
}

func (o *Origin) exchange(id credit) *exchange { return &o.exchanges[id-1] }

func (o *Origin) reserve(i uint32) *exchange {
	a := &o.slots[i]
	a.pending = o.free
	e := o.exchange(a.pending)
	o.free, e.next = e.next, 0
	e.slot = i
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
	i, ok := o.index.claim()
	if !ok {
		return lobby.Session{}, iox.ErrWouldBlock
	}
	// Every generation consumed a publication. The position budget above
	// therefore also guarantees a fresh generation for this slot.
	a := &o.slots[i]
	a.generation++
	a.phase = claiming
	s := o.session(i)
	o.reserve(i).playerOrSequence = uint64(player)
	o.provisional++
	o.post(a.pending)
	return s, nil
}

// Submit accepts a new request or an identical outstanding copy.
// Use [Origin.Publish] to distinguish the two.
func (o *Origin) Submit(s lobby.Session, q lobby.Request) error {
	_, err := o.Publish(s, q)
	return err
}

// Publish reports whether the origin posted a new command to the owner.
// An identical outstanding request coalesces and returns (false, nil).
// An error publishes nothing. Only an owner decision consumes a sequence.
func (o *Origin) Publish(s lobby.Session, q lobby.Request) (bool, error) {
	a := o.lookup(s)
	if o.sealed || a == nil || a.phase != granted || !q.Valid() {
		return false, ErrSession
	}
	if a.pending != 0 {
		if o.exchange(a.pending).matches(&q) {
			return false, nil
		}
		return false, ErrPending
	}
	if err := o.available(1); err != nil {
		return false, err
	}
	i := s.Slot - o.start
	o.reserve(i).prepare(&q)
	o.post(a.pending)
	return true, nil
}

// Retire seals the association immediately. Even an unanswered claim can
// require retirement. The slot stays charged through an active offer.
func (o *Origin) Retire(s lobby.Session) {
	a := o.lookup(s)
	if a == nil || a.phase == retiring {
		return
	}
	i := s.Slot - o.start
	o.index.close(i)
	n := o.published.Load()
	if end := o.retire(i, n); end != n {
		o.publish(end)
	}
}

// The caller has removed i from the open set. Only an unobserved claim
// or grant still owes the owner a ticket. A refusal settles locally.
func (o *Origin) retire(i uint32, end uint64) uint64 {
	a := &o.slots[i]
	if a.phase == refused {
		a.phase = vacant
	} else {
		if a.phase == granted {
			o.grants--
		} else {
			o.provisional--
		}
		a.phase = retiring
		o.order.put(end, uint64(len(o.exchanges))+uint64(i))
		end++
	}
	if id := a.pending; id != 0 && id != o.offering && o.exchange(id).prev != 0 {
		o.discharge(a)
	}
	return end
}

// The ring holds due answers followed by stalled ones. Insert immediately
// after the due prefix, preserving the order of both parts.
func (o *Origin) enqueue(id credit) {
	e := o.exchange(id)
	e.stalled = 0
	if o.ready == 0 {
		e.prev, e.next = id, id
		o.ready = id
	} else {
		before := o.ready
		if o.through == 0 {
			o.ready = id
		} else {
			before = o.exchange(o.through).next
		}
		next := o.exchange(before)
		e.prev, e.next = next.prev, before
		o.exchange(next.prev).next = id
		next.prev = id
	}
	o.through = id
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

func (o *Origin) unlink(id credit) {
	e := o.exchange(id)
	o.finishTurn(id)
	if e.next == id {
		o.ready = 0
		return
	}
	o.exchange(e.prev).next = e.next
	o.exchange(e.next).prev = e.prev
	if o.ready == id {
		o.ready = e.next
	}
}

func (o *Origin) discharge(a *slot) {
	id := a.pending
	e := o.exchange(id)
	if e.prev != 0 {
		o.unlink(id)
	}
	// A refused claim can retire inside its own offer. Only now has the
	// callback returned the last borrow of that slot.
	if a.phase == vacant {
		o.index.release(e.slot)
	}
	*e = exchange{next: o.free}
	o.free, a.pending = id, 0
}

func (o *Origin) receive(rotate bool) bool {
	n := o.observed
	if n == o.answered.Load() {
		return false
	}
	i, e := o.resolve(o.order.get(n))
	o.observed = n + 1
	a := &o.slots[i]
	if e == nil {
		a.phase = vacant
		o.index.release(i)
	} else if a.phase == retiring {
		o.discharge(a)
	} else {
		if rotate {
			o.Recheck()
		}
		o.enqueue(a.pending)
		if e.op == 0 {
			o.provisional--
			if e.result == lobby.OK {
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
// A refusal moves it to the back unless Retire ran. A new answer renews
// the pass for all waiting replies. Once due, at most depth-1 other
// offers can precede a reply that remains live.
//
// Step reports progress only for a drained return or a settled offer.
// Use Runnable to decide whether to continue immediately. Calling Step
// after a completed pass gives each remaining reply another turn.
func (o *Origin) Step(offer func(lobby.Decision) bool) bool {
	return o.step(offer, true)
}

// StepReady drains at most one return and offers the oldest reply due a
// turn. It has the same custody and progress rules as [Origin.Step].
// Use StepReady for independent output queues. Only a new answer, a
// matching [Origin.Wake] or a general [Origin.Recheck] adds work. A
// refusal leaves that reply waiting for a wake or recheck. Arrange a
// bounded recheck for missing hints or changes in authority.
func (o *Origin) StepReady(offer func(lobby.Decision) bool) bool {
	return o.step(offer, false)
}

func (o *Origin) step(offer func(lobby.Decision) bool, rotate bool) bool {
	received := o.receive(rotate)
	if rotate && o.through == 0 {
		o.Recheck()
	}
	if o.through == 0 {
		return received
	}
	id := o.ready
	e := o.exchange(id)
	i := e.slot
	a := &o.slots[i]
	// Keep the head linked and charged. Retire can remove other answers
	// during the callback, so read the successor only after it returns.
	o.offering = id
	taken := offer(e.reply(o.session(i)))
	o.offering = 0
	if !taken && (a.phase == granted || a.phase == refused) {
		o.finishTurn(id)
		e.stalled = o.pass
		o.ready = e.next
		return received
	}
	if a.phase == refused {
		o.index.close(i)
		a.phase = vacant
	}
	o.discharge(a)
	return true
}

// Wake gives one stalled reply a turn behind all turns already due.
// It returns false for a stale session, a missing reply or one already due.
// Call between steps. Repeated hints cannot postpone an existing turn.
func (o *Origin) Wake(s lobby.Session) bool {
	a := o.lookup(s)
	if a == nil || a.pending == 0 || o.exchange(a.pending).stalled != o.pass {
		return false
	}
	o.unlink(a.pending)
	o.enqueue(a.pending)
	return true
}

// Recheck gives every stalled reply a turn. Call between steps.
func (o *Origin) Recheck() {
	if o.ready == 0 {
		return
	}
	last := o.exchange(o.ready).prev
	if o.through == last {
		return
	}
	o.through = last
	// An old mark survives this promotion and at most depth-1 more.
	// Each further advance requires a fresh refusal ahead of that reply.
	// New turns join behind it, so depth+1 labels prevent a false wake.
	o.pass++
	if o.pass > o.Depth()+1 {
		o.pass = 1
	}
}

// Runnable reports an unread return or a reply still due a turn.
// If false while Pending, arrange a later wake. The owner can publish
// another return immediately after this check.
func (o *Origin) Runnable() bool { return o.through != 0 || o.observed != o.answered.Load() }

// Seal stops new work while permitting accepted requests to finish.
func (o *Origin) Seal() { o.sealed = true }

// Stop seals the origin and withdraws its open sessions in slot order.
// Continue calling Step until Settled.
func (o *Origin) Stop() {
	o.Seal()
	n := o.published.Load()
	end := n
	for {
		i, ok := o.index.withdraw()
		if !ok {
			break
		}
		end = o.retire(i, end)
	}
	// Each retirement already owns a position. Expose the entire suffix
	// with one store and one wake, even when the ring wraps.
	if end != n {
		o.publish(end)
	}
}

// Settled reports whether every session has retired and all work has returned.
func (o *Origin) Settled() bool { return o.grants == 0 && !o.Pending() }

// Pending reports whether Step needs a future wake even without new input.
// Every outstanding item is either an unobserved ticket or a ready answer.
// An idle grant keeps Settled false without making Pending true.
func (o *Origin) Pending() bool { return o.ready != 0 || o.observed != o.published.Load() }
