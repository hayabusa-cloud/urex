// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import "math"

type place struct {
	generation uint64
	claim      uint32 // Session slot plus one. Release precedes slot reuse.
}

type room struct {
	seats      []place
	generation uint64
	count      int
	exhausted  uint32 // Empty places whose last generation has retired.
	closed     bool
}

func (r *room) hasSpace() bool {
	return r.count+int(r.exhausted) < len(r.seats)
}

func (l *Lobby) find(id Room) *room {
	if int(id.Pool) >= len(l.pools) || int(id.Slot) >= len(l.pools[id.Pool]) {
		return nil
	}
	r := &l.pools[id.Pool][id.Slot]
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
	r.closed = !open
	return true
}

func (l *Lobby) release(c *claim) {
	m := c.seat
	r := l.find(m.Room)
	s := &r.seats[m.Seat]
	s.claim = 0
	r.count--
	if s.generation == math.MaxUint64 {
		r.exhausted++
	}
	c.seat = Membership{}
}

// The owner has established hasSpace and the grant covers the entire room.
// Only the chosen room needs a search for its lowest issuable seat.
func (r *room) install(session Session, id Room) Membership {
	i := 0
	for r.seats[i].claim != 0 || r.seats[i].generation == math.MaxUint64 {
		i++
	}
	s := &r.seats[i]
	s.generation++
	s.claim = session.Slot + 1
	r.generation = id.Generation
	r.closed = false
	r.count++
	return Membership{session, id, uint32(i), s.generation}
}

func (l *Lobby) apply(s Session, q Request) Result {
	c := &l.claims[s.Slot]
	switch q.Op {
	case Status:
		return OK
	case Leave:
		if c.seat != q.Seat {
			return Unavailable
		}
		l.release(c)
		return OK
	}
	if c.seat.Generation != 0 {
		if q.Op == Join && c.seat.Room == q.Target || q.Op == Fill && c.seat.Room.Pool == q.Pool {
			return OK
		}
		return Conflict
	}
	if q.Op == Fill {
		return l.fill(s, q.Pool)
	}
	r := l.find(q.Target)
	if r == nil || r.closed || !r.hasSpace() {
		return Unavailable
	}
	if l.eligible != nil && !l.eligible(c.player, q.Target, false) {
		return Ineligible
	}
	c.seat = r.install(s, q.Target)
	return OK
}

// Prefer the fullest eligible room, then the lowest slot. Creation is legal
// only after every occupied candidate has been considered.
func (l *Lobby) fill(s Session, pool uint32) Result {
	if int(pool) >= len(l.pools) {
		return Unavailable
	}
	c := &l.claims[s.Slot]
	rooms := l.pools[pool]
	best := -1
	refused := false
	for i := range rooms {
		r := &rooms[i]
		if r.closed || r.count == 0 || !r.hasSpace() || best >= 0 && r.count <= rooms[best].count {
			continue
		}
		if l.eligible != nil && !l.eligible(c.player, Room{pool, uint32(i), r.generation}, false) {
			refused = true
			continue
		}
		best = i
		// Every room in this pool has the same capacity. Later ties lose.
		if r.count == len(r.seats)-1 {
			break
		}
	}
	if best >= 0 {
		c.seat = rooms[best].install(s, Room{pool, uint32(best), rooms[best].generation})
		return OK
	}
	for i := range rooms {
		r := &rooms[i]
		if r.count != 0 || r.generation == math.MaxUint64 || !r.hasSpace() {
			continue
		}
		id := Room{pool, uint32(i), r.generation + 1}
		if l.eligible != nil && !l.eligible(c.player, id, true) {
			refused = true
			continue
		}
		c.seat = r.install(s, id)
		return OK
	}
	if refused {
		return Ineligible
	}
	return PoolFull
}
