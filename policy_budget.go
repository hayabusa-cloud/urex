// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "time"

// Resources accounts for distinct units; byte quota cannot stand in for request
// or metadata capacity. Reservations promise capacity before acquiring storage.
// The caller must charge every selected resource and return only after use ends.
type Resources struct {
	Bytes, Blocks, Records, Spans, Requests, Receipts, Waiters int
}

func (r Resources) values() [7]int {
	return [7]int{r.Bytes, r.Blocks, r.Records, r.Spans, r.Requests, r.Receipts, r.Waiters}
}
func (r Resources) valid() bool {
	for _, n := range r.values() {
		if n < 0 {
			return false
		}
	}
	return true
}
func (r Resources) fits(limit Resources) bool {
	a, b := r.values(), limit.values()
	for i, n := range a {
		if n < 0 || n > b[i] {
			return false
		}
	}
	return true
}
func (r Resources) add(s Resources) Resources {
	return Resources{r.Bytes + s.Bytes, r.Blocks + s.Blocks, r.Records + s.Records,
		r.Spans + s.Spans, r.Requests + s.Requests, r.Receipts + s.Receipts, r.Waiters + s.Waiters}
}
func (r Resources) sub(s Resources) Resources {
	return Resources{r.Bytes - s.Bytes, r.Blocks - s.Blocks, r.Records - s.Records,
		r.Spans - s.Spans, r.Requests - s.Requests, r.Receipts - s.Receipts, r.Waiters - s.Waiters}
}

// Reservation identifies one outstanding capacity promise. Copies do not
// duplicate authority. A zero ticket is invalid. Return it once on the owner
// goroutine; returning capacity does not cancel or settle external activity.
type Reservation struct {
	ledger     *policyState
	slot       int
	generation uint64
}

type policyClaim struct {
	generation    uint64
	endpoint      Endpoint
	amount        Resources
	next          int
	live, control bool
}

func (p *policyState) reserve(e Endpoint, amount Resources, control bool) (Reservation, error) {
	s := p.lookup(e)
	if s == nil || !control && !s.life.live() {
		return Reservation{}, ErrClosed
	}
	if !control && p.expired(e, time.Now()) {
		p.abort(e, ErrDeadline)
		return Reservation{}, ErrDeadline
	}
	free, used, cap := &p.ordinaryFree, &p.used, p.budget.sub(p.controlReserve)
	if control {
		free, used, cap = &p.controlFree, &p.controlUsed, p.controlReserve
	}
	if *free < 0 || !amount.fits(cap.sub(*used)) {
		p.observe(e, PressureObservation, 1)
		return Reservation{}, ErrWouldBlock
	}
	i := *free
	c := &p.claims[i]
	*free = c.next
	c.generation++
	if c.generation == 0 {
		return Reservation{}, ErrWouldBlock
	}
	c.endpoint, c.amount, c.live = e, amount, true
	*used = used.add(amount)
	s.claims++
	return Reservation{ledger: p, slot: i, generation: c.generation}, nil
}

// Return releases exactly the charge held by this ticket. It also permits
// resident retirement when the host and all synchronous callbacks have settled.
// Duplicate/stale returns report ErrClosed and cannot credit a reused slot.
func (r Reservation) Return() error {
	p := r.ledger
	if p == nil {
		return ErrClosed
	}
	c := &p.claims[r.slot]
	if !c.live || c.generation != r.generation {
		return ErrClosed
	}
	e := c.endpoint
	free, used := &p.ordinaryFree, &p.used
	if c.control {
		free, used = &p.controlFree, &p.controlUsed
	}
	*used = used.sub(c.amount)
	c.live = false
	c.endpoint, c.amount = Endpoint{}, Resources{}
	c.next, *free = *free, r.slot
	p.slots[e.slot].claims--
	p.tryRetire(e.slot)
	return nil
}
