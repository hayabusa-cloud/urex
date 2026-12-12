// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package bridge transfers owned requests to one serial lobby owner.
// Each origin has a disjoint session range. Requests and their replies share
// one FIFO order, including refusals and retirement acknowledgments. Local
// delivery rotates stalled answers behind the other ready sessions.
package bridge

import "code.hybscloud.com/urex/lobby"

type kind uint8

const (
	claim kind = iota + 1
	command
	retire
)

type ticket struct {
	slot uint32
	kind kind
}

// Owner services the lobby on one goroutine. Configure before starting the origins.
type Owner struct {
	lobby   *lobby.Lobby
	origins []Origin
	next    int
	ready   chan struct{}
}

// New takes exclusive command ownership of a fresh lobby. Each origin can
// charge depth ordinary operations and one retirement per session slot.
// Only the ordinary operations need request and answer storage.
func New(l *lobby.Lobby, origins, slots, depth int) (*Owner, error) {
	if l == nil || origins < 1 || slots < 1 || depth < 1 || depth > slots || origins > l.Capacity()/slots {
		return nil, lobby.ErrConfig
	}
	owner := &Owner{lobby: l, origins: make([]Origin, origins), ready: make(chan struct{}, 1)}
	for i := range owner.origins {
		o := &owner.origins[i]
		o.start = uint32(i * slots)
		o.slots = make([]slot, slots)
		o.vacancies = newVacancies(slots)
		o.exchanges = make([]exchange, depth)
		o.free = 1
		for j := 1; j < depth; j++ {
			o.exchanges[j-1].next = credit(j + 1)
		}
		o.notify = owner.ready
		o.order = make([]ticket, slots+depth)
	}
	return owner, nil
}

// Origin returns the endpoint assigned to loop i. Use one consumer per endpoint.
func (b *Owner) Origin(i int) *Origin { return &b.origins[i] }

// Ready is a coalesced hint. Call Step until idle before waiting on Ready.
// Keep servicing requests until every origin has stopped and settled.
func (b *Owner) Ready() <-chan struct{} { return b.ready }

// Step takes at most one item in round-robin order. Record an effective
// membership change on this owner before the result becomes visible. The
// optional callback must be bounded and must not reenter Step.
func (b *Owner) Step(change func(lobby.Change)) bool {
	for range b.origins {
		o := &b.origins[b.next]
		b.next = (b.next + 1) % len(b.origins)
		n := o.answered.Load()
		if n == o.published.Load() {
			continue
		}
		item := o.order[n%uint64(len(o.order))]
		s := o.session(item.slot)
		var x lobby.Change
		switch item.kind {
		case claim:
			e := o.exchange(o.slots[item.slot].pending)
			e.answer = lobby.Decision{Session: s, Result: b.lobby.Claim(s, e.player)}
		case command:
			e := o.exchange(o.slots[item.slot].pending)
			e.answer, x = b.lobby.Decide(s, e.request)
		case retire:
			// The exchange may still be in use or already reassigned.
			// Acknowledge retirement using only the session identity.
			x = b.lobby.Retire(s)
		}
		if x.Player != 0 && change != nil {
			change(x)
		}
		o.answered.Store(n + 1)
		return true
	}
	return false
}
