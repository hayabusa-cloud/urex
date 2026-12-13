// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package bridge transfers owned requests to one serial lobby owner.
// Each origin has a disjoint session range. Requests and their replies share
// one FIFO order, including refusals and retirement acknowledgments. Local
// delivery can rotate stalled answers or wait for per-session capacity.
package bridge

import "code.hybscloud.com/urex/lobby"

// Owner services the lobby on one goroutine. Configure before starting the origins.
type Owner struct {
	lobby    *lobby.Lobby
	origins  []Origin
	arrivals []arrivalWord
	next     int
	ready    chan struct{}
}

// New takes exclusive command ownership of a fresh lobby. Each origin can
// charge depth ordinary operations and one retirement per session slot.
// Only the ordinary operations need request and answer storage.
func New(l *lobby.Lobby, origins, slots, depth int) (*Owner, error) {
	if l == nil || origins < 1 || slots < 1 || depth < 1 || depth > slots || origins > l.Capacity()/slots {
		return nil, lobby.ErrConfig
	}
	owner := &Owner{
		lobby:    l,
		origins:  make([]Origin, origins),
		arrivals: make([]arrivalWord, (origins+63)/64),
		ready:    make(chan struct{}, 1),
	}
	for i := range owner.arrivals {
		owner.arrivals[i].notify = owner.ready
	}
	initSlotIndexes(owner.origins, slots)
	for i := range owner.origins {
		o := &owner.origins[i]
		o.word = &owner.arrivals[i/64]
		o.shift = uint8(i & 63)
		if origins == 1 {
			o.shift = directOrigin
		}
		o.start = uint32(i * slots)
		o.slots = make([]slot, slots)
		o.exchanges = make([]exchange, depth)
		o.free, o.pass = 1, 1
		for j := 1; j < depth; j++ {
			o.exchanges[j-1].next = credit(j + 1)
		}
		o.order = newTicketOrder(slots + depth)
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
	if len(b.origins) == 1 {
		o := &b.origins[0]
		n := o.answered.Load()
		if n == o.published.Load() {
			return false
		}
		b.answer(o, n, change)
		return true
	}
	start := b.next
	return b.serve(start, len(b.origins), change) || start != 0 && b.serve(0, start, change)
}

func (b *Owner) answer(o *Origin, n uint64, change func(lobby.Change)) {
	i, e := o.resolve(o.order.get(n))
	s := o.session(i)
	var x lobby.Change
	switch {
	case e == nil:
		x = b.lobby.Retire(s)
	case e.op == 0:
		e.result = b.lobby.Claim(s, lobby.Player(e.playerOrSequence))
	default:
		var d lobby.Decision
		d, x = b.lobby.Decide(s, e.request())
		e.complete(d.Result, d.Decided, d.Membership)
	}
	if x.Player != 0 && change != nil {
		change(x)
	}
	o.answered.Store(n + 1)
}
