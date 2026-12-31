// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import (
	"math"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/urex/lobby/internal/vacancy"
)

type pool struct {
	rooms       []room
	seats       []uint64 // Per room, fullness words followed by seat generations.
	capacity    uint32   // Places per room.
	layout      vacancy.Layout
	root, first uint32 // Candidate links, slot plus one.
}

type room struct {
	generation uint64
	count      uint32
	exhausted  uint32 // Empty places whose last generation has retired.
	child      [2]uint32
	next       uint32
	height     uint8 // Zero outside the candidate tree.
	open       bool
}

func (p *pool) places(slot uint32) (full, generations []uint64) {
	n := int(p.capacity)
	words := vacancy.Words(n)
	start := int(slot) * (words + n)
	mid := start + words
	end := mid + n
	return p.seats[start:mid:mid], p.seats[mid:end:end]
}

func (l *Lobby) find(id Room) *room {
	if int(id.Pool) >= len(l.pools) || int(id.Slot) >= len(l.pools[id.Pool].rooms) {
		return nil
	}
	r := &l.pools[id.Pool].rooms[id.Slot]
	if r.count == 0 || r.generation != id.Generation {
		return nil
	}
	return r
}

// SetOpen controls new admissions to a live room without displacing existing players.
func (l *Lobby) SetOpen(id Room, open bool) bool {
	r := l.find(id)
	if r == nil {
		return false
	}
	if r.open != open {
		r.open = open
		l.pools[id.Pool].update(id.Slot, r.count)
	}
	return true
}

func (l *Lobby) release(c *claim) {
	m := c.seat
	p := &l.pools[m.room.Pool]
	r := &p.rooms[m.room.Slot]
	if m.generation == math.MaxUint64 {
		r.exhausted++
	} else {
		full, _ := p.places(m.room.Slot)
		p.layout.At(len(full), int(m.number)).Flip(full)
	}
	p.update(m.room.Slot, r.count-1)
	c.seat = assignment{}
}

// A candidate has a real vacancy before any padding in seat order.
// Padding bits can therefore stay clear even in a full room.
func (p *pool) install(id Room) assignment {
	r := &p.rooms[id.Slot]
	full, generations := p.places(id.Slot)
	i := p.layout.Rank(len(full), vacancy.Take(full))
	generations[i]++
	r.generation = id.Generation
	r.open = true
	p.update(id.Slot, r.count+1)
	return assignment{room: id, number: i, generation: generations[i]}
}

func (l *Lobby) apply(s Session, q *Request) Result {
	c := &l.claims[s.Slot]
	switch q.Op {
	case Status:
		return OK
	case Leave:
		if c.seat.membership(s) != q.Seat {
			return Unavailable
		}
		l.release(c)
		return OK
	}
	if c.seat.generation != 0 {
		if q.Op == Join && c.seat.room == q.Target || q.Op == Fill && c.seat.room.Pool == q.Pool {
			return OK
		}
		return Conflict
	}
	if q.Op == Fill {
		return l.fill(c, q.Pool)
	}
	r := l.find(q.Target)
	if r == nil || r.height == 0 {
		return Unavailable
	}
	p := &l.pools[q.Target.Pool]
	if l.policy.Eligible != nil && !l.policy.Eligible(p.candidate(c.player, q.Target, r)) {
		return Ineligible
	}
	c.seat = p.install(q.Target)
	return OK
}

func (l *Lobby) fill(c *claim, pool uint32) Result {
	if int(pool) >= len(l.pools) {
		return Unavailable
	}
	p := &l.pools[pool]
	if p.first == 0 {
		return PoolFull
	}
	var id Room
	if l.policy.Eligible == nil && l.policy.Cost == nil {
		// Every vacancy is a zero-cost grant in index order.
		id = p.offer(pool, p.first-1)
	} else {
		id = p.choose(pool, c.player, l.policy)
		if id.Generation == 0 {
			return Ineligible
		}
	}
	c.seat = p.install(id)
	return OK
}

func (p *pool) offer(pool, slot uint32) Room {
	r := &p.rooms[slot]
	id := Room{pool, slot, r.generation}
	if r.count == 0 {
		id.Generation++
	}
	return id
}

func (p *pool) candidate(player Player, id Room, r *room) Candidate {
	return Candidate{Player: player, Room: id, Occupied: r.count, Available: p.capacity - r.count - r.exhausted}
}

// The index orders vacancies independently of the player. Its first
// empty slot ends the search if any live room granted admission.
func (p *pool) choose(poolID uint32, player Player, policy Policy) Room {
	var best Candidate
	lowest := uint64(math.MaxUint64)
	for link := p.first; link != 0; {
		slot := link - 1
		r := &p.rooms[slot]
		if r.count == 0 && best.Occupied != 0 {
			break
		}
		link = r.next
		id := p.offer(poolID, slot)
		c := p.candidate(player, id, r)
		if policy.Eligible != nil && !policy.Eligible(c) {
			continue
		}
		if policy.Cost == nil {
			return id
		}
		// A first grant at the end of its class has no competitor.
		if best.Room.Generation == 0 && (link == 0 || r.count != 0 && p.rooms[link-1].count == 0) {
			return id
		}
		cost := policy.Cost(cove.Observe(c, lowest))
		if cost == 0 {
			return id
		}
		// The first grant wins even if its cost reaches the ceiling.
		if best.Room.Generation == 0 || cost < lowest {
			best, lowest = c, cost
		}
	}
	return best.Room
}
