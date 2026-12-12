// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import (
	"math"
	"math/bits"
	"testing"
)

func TestPoolLayout(t *testing.T) {
	for _, pools := range [][]Pool{
		nil, {{0, 1}}, {{1, -1}}, {{1 << 30, 1 << 30}},
		// Each pool fits separately. Their combined seat storage does not.
		{{1 << 29, 1 << 29}, {1 << 29, 1 << 29}},
	} {
		if l, err := New(1, pools, nil); l != nil || err != ErrConfig {
			t.Fatal(pools, err)
		}
	}
	pools := []Pool{{2, 1}, {1, 3}, {3, 2}}
	l, err := New(1, pools, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[*place]bool)
	for i, p := range pools {
		rs := l.pools[i]
		if len(rs) != p.Rooms || cap(rs) != p.Rooms {
			t.Fatal(i, len(rs), cap(rs))
		}
		for _, r := range rs {
			if len(r.seats) != p.Seats || cap(r.seats) != p.Seats {
				t.Fatal(i, len(r.seats), cap(r.seats))
			}
			for j := range r.seats {
				s := &r.seats[j]
				if seen[s] {
					t.Fatal("shared place", i, j)
				}
				seen[s] = true
			}
		}
	}
}

func TestSerialPlacement(t *testing.T) {
	l, err := New(9, []Pool{{3, 3}, {1, 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seats := map[Player]Membership{}
	type entry struct {
		request Request
		answer  Decision
	}
	history := map[Session]entry{}
	for i := range 9 {
		l.Claim(Session{uint32(i), 1}, Player(i+1))
	}
	do := func(p Player, q Request, result Result, answer Membership) {
		t.Helper()
		s := Session{uint32(p - 1), 1}
		q.Sequence = history[s].request.Sequence + 1
		prev := seats[p]
		want := Decision{s, q.Sequence, result, answer, true}
		if result == OK {
			if answer == (Membership{}) {
				delete(seats, p)
			} else {
				seats[p] = answer
			}
		}
		var expected Change
		if prev != seats[p] {
			expected = Change{p, prev, seats[p]}
		}
		d, x := l.Decide(s, q)
		if d != want || x != expected {
			t.Fatal(p, q, d, want, x, expected)
		}
		// Keep full answers in the reference ledger. Retry every live row
		// after each placement, refusal and departure by any player.
		history[s] = entry{q, want}
		for id, row := range history {
			if got, delta := l.Decide(id, row.request); got != row.answer || delta != (Change{}) {
				t.Fatal("replay", id, row, got, delta)
			}
		}
		seen := map[Player]bool{}
		for pool, rs := range l.pools {
			for slot, r := range rs {
				count := 0
				for j, place := range r.seats {
					if place.claim == 0 {
						continue
					}
					count++
					c := l.claims[place.claim-1]
					id := Session{place.claim - 1, c.generation}
					m := Membership{id, Room{uint32(pool), uint32(slot), r.generation}, uint32(j), place.generation}
					if seen[c.player] || c.seat != m || seats[c.player] != m {
						t.Fatal("index mismatch", c, m)
					}
					seen[c.player] = true
				}
				if count != r.count {
					t.Fatal(count, r.count)
				}
			}
		}
		if len(seen) != len(seats) {
			t.Fatal(seen, seats)
		}
	}
	seat := func(player, room, slot uint32, gen uint64) Membership {
		return Membership{Session{player - 1, 1}, Room{0, room, 1}, slot, gen}
	}
	a, b := seat(1, 0, 0, 1), seat(2, 1, 0, 1)
	replacement := seat(5, 1, 0, 2)
	var none Membership
	fill := Request{Op: Fill}
	do(1, fill, OK, a)
	if !l.SetOpen(a.Room, false) {
		t.Fatal("close")
	}
	do(2, fill, OK, b)
	do(3, Request{Op: Join, Target: a.Room}, Unavailable, none)
	do(3, Request{Op: Join, Target: b.Room}, OK, seat(3, 1, 1, 1))
	l.SetOpen(a.Room, true)
	do(4, fill, OK, seat(4, 1, 2, 1))
	do(2, Request{Op: Fill, Pool: 1}, Conflict, none)
	do(1, Request{Op: Join, Target: b.Room}, Conflict, none)
	do(1, Request{Op: Join, Target: a.Room}, OK, a)
	do(2, Request{Op: Leave, Seat: b}, OK, none)
	do(5, fill, OK, replacement)
	do(2, Request{Op: Leave, Seat: b}, Unavailable, none)
	do(5, Request{Op: Leave, Seat: replacement}, OK, none)
	do(4, Request{Op: Leave, Seat: seats[4]}, OK, none)
	do(6, fill, OK, seat(6, 0, 1, 1))
}

// Populate a three-by-three pool, then retire arbitrary occupants. The oracle
// ranks individual free places using only the two input masks.
func TestRoomFirst(t *testing.T) {
	q := Request{Sequence: 1, Op: Fill}
	const full = 1<<9 - 1
	for occupied := 0; occupied <= full; occupied++ {
		for grants := range 1 << 3 {
			l, err := New(10, []Pool{{3, 3}}, func(p Player, r Room, creating bool) bool {
				if p != 10 {
					return true
				}
				empty := occupied>>(3*r.Slot)&7 == 0
				return creating == empty && grants&(1<<r.Slot) != 0
			})
			if err != nil {
				t.Fatal(err)
			}
			for k := range 9 {
				s := Session{uint32(k), 1}
				m := Membership{s, Room{0, uint32(k / 3), 1}, uint32(k % 3), 1}
				if l.Claim(s, Player(k+1)) != OK {
					t.Fatal(k)
				}
				if d, x := l.Decide(s, q); d.Membership != m || x.After != m {
					t.Fatal(k, d, x)
				}
			}
			s := Session{9, 1}
			if l.Claim(s, 10) != OK {
				t.Fatal("claim")
			}
			want := Decision{Session: s, Sequence: 1, Decided: true, Result: PoolFull}
			if occupied != full {
				want.Result = Ineligible
			}
			best := -1
			for k := range 9 {
				if occupied&(1<<k) != 0 {
					continue
				}
				old := Session{uint32(k), 1}
				if x := l.Retire(old); x.Player != Player(k+1) || x.Before.Session != old {
					t.Fatal(k, x)
				}
				room := k / 3
				score := bits.OnesCount(uint(occupied >> (3 * room) & 7))
				if grants&(1<<room) == 0 || score <= best {
					continue
				}
				best = score
				id := Room{0, uint32(room), 1}
				if score == 0 {
					id.Generation++
				}
				want.Result = OK
				want.Membership = Membership{s, id, uint32(k % 3), 2}
			}
			var delta Change
			if best >= 0 {
				delta = Change{Player: 10, After: want.Membership}
			}
			if got, x := l.Decide(s, q); got != want || x != delta {
				t.Fatalf("occupied %09b grants %03b: got %v %v, want %v %v", occupied, grants, got, x, want, delta)
			}
		}
	}
}

func TestExhaustedSeatInLiveRoom(t *testing.T) {
	l, _ := New(2, []Pool{{1, 3}}, nil)
	a, b := Session{0, 1}, Session{1, 1}
	l.Claim(a, 1)
	l.Claim(b, 2)
	r := &l.pools[0][0]
	r.seats[0].generation = math.MaxUint64 - 1
	fill := Request{Sequence: 1, Op: Fill}
	last, _ := l.Decide(a, fill)
	neighbor, _ := l.Decide(b, fill)
	if last.Membership.Generation != math.MaxUint64 || neighbor.Membership.Seat != 1 || r.exhausted != 0 || !r.hasSpace() {
		t.Fatal(last, neighbor, r)
	}
	if x := l.Retire(a); x.Before != last.Membership || r.exhausted != 1 || !r.hasSpace() {
		t.Fatal(x, r)
	}
	next := Session{0, 2}
	if l.Claim(next, 3) != OK {
		t.Fatal("reclaim")
	}
	room := neighbor.Membership.Room
	d, x := l.Decide(next, Request{Sequence: 1, Op: Join, Target: room})
	want := Membership{next, room, 2, 1}
	if d.Membership != want || x.After != want || r.hasSpace() || r.seats[2].claim != 1 {
		t.Fatal(d, x, r)
	}
	if stale := l.Retire(a); stale != (Change{}) || r.hasSpace() {
		t.Fatal(stale, r)
	}
	if x := l.Retire(next); x.Before != want || !r.hasSpace() || r.exhausted != 1 {
		t.Fatal(x, r)
	}
}

func TestFinalCounters(t *testing.T) {
	l, _ := New(1, []Pool{{2, 1}}, nil)
	s := Session{0, 1}
	l.Claim(s, 1)
	l.pools[0][0].generation = math.MaxUint64
	last := &l.pools[0][1]
	last.seats[0].generation = math.MaxUint64 - 1
	final, _ := l.Decide(s, Request{Sequence: 1, Op: Fill})
	if final.Membership.Generation != math.MaxUint64 || last.exhausted != 0 || last.hasSpace() {
		t.Fatal(final, last)
	}
	left, _ := l.Decide(s, Request{Sequence: 2, Op: Leave, Seat: final.Membership})
	if left.Result != OK || last.exhausted != 1 || last.hasSpace() {
		t.Fatal(left, last)
	}
	l.claims[0].last.Sequence = math.MaxUint64 - 1
	q := Request{Sequence: math.MaxUint64, Op: Fill}
	d, _ := l.Decide(s, q)
	if again, x := l.Decide(s, q); d.Result != PoolFull || again != d || x != (Change{}) {
		t.Fatal(d, again, x)
	}
	q.Sequence = 1
	if next, _ := l.Decide(s, q); next.Decided {
		t.Fatal(next)
	}
}
