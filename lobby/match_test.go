// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import (
	"cmp"
	"math"
	"math/bits"
	"slices"
	"testing"
	"unsafe"

	"code.hybscloud.com/urex/lobby/internal/vacancy"
)

func TestPoolLayout(t *testing.T) {
	if a, c := unsafe.Sizeof(argument{}), unsafe.Sizeof(claim{}); a != 40 || c != 112 {
		t.Fatal("unexpected bytes per argument and claim", a, c)
	}
	if r, p := unsafe.Sizeof(room{}), unsafe.Sizeof(pool{}); r != 32 || p != 64 {
		t.Fatal("unexpected bytes per room and pool", r, p)
	}
	for _, pools := range [][]Pool{
		nil, {{0, 1}}, {{1, -1}}, {{1 << 30, 1 << 30}},
		// The rooms and generations fit until the summaries are charged.
		{{1 << 31, (1 << 29) - 16}},
		// Each pool fits separately. Their combined seat storage does not.
		{{1 << 30, 1 << 29}, {1 << 30, 1 << 29}},
	} {
		if l, err := New(1, pools, nil); l != nil || err != ErrConfig {
			t.Fatal(pools, err)
		}
	}
	pools := []Pool{{2, 1}, {1, 3}, {3, 2}, {2, 65}, {2, 127}, {2, 128}}
	l, err := New(1, pools, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[*uint64]bool)
	for i, config := range pools {
		p := &l.pools[i]
		if len(p.rooms) != config.Rooms || cap(p.rooms) != config.Rooms {
			t.Fatal(i, len(p.rooms), cap(p.rooms))
		}
		words := (config.Seats - 1 + 62) / 63
		want := config.Rooms * (words + config.Seats)
		if len(p.seats) != want || cap(p.seats) != want {
			t.Fatal(i, len(p.seats), cap(p.seats), want)
		}
		for slot := range p.rooms {
			full, generations := p.places(uint32(slot))
			if len(full) != words || cap(full) != words ||
				len(generations) != config.Seats || cap(generations) != config.Seats {
				t.Fatal(i, slot, len(full), cap(full), len(generations), cap(generations))
			}
			for _, part := range [][]uint64{full, generations} {
				for j := range part {
					if seen[&part[j]] {
						t.Fatal("shared storage", i, slot, j)
					}
					seen[&part[j]] = true
				}
			}
		}
	}
}

func TestReplayArguments(t *testing.T) {
	l, err := New(1, []Pool{{1, 1}}, nil)
	s := Session{0, 1}
	if err != nil || l.Claim(s, 1) != OK {
		t.Fatal("claim", err)
	}
	room := Room{Generation: 1}
	seat := Membership{Session: s, Room: room, Generation: 1}
	for _, bad := range []Request{
		{Sequence: 1},
		{Sequence: 1, Op: Join},
		{Sequence: 1, Op: Leave, Seat: Membership{Room: room, Generation: 1}},
		{Sequence: 1, Op: Leave, Seat: Membership{Session: s, Generation: 1}},
		{Sequence: 1, Op: Leave, Seat: Membership{Session: s, Room: room}},
	} {
		want := Decision{Session: s, Sequence: 1, Result: Invalid}
		if d, x := l.Decide(s, bad); bad.Valid() || d != want || x != (Change{}) {
			t.Fatal(bad, d, x)
		}
	}
	for _, row := range []struct {
		request Request
		result  Result
	}{
		{Request{Sequence: 1, Op: Leave, Seat: seat}, Unavailable},
		{Request{Sequence: 2, Op: Join, Target: room}, Unavailable},
		{Request{Sequence: 3, Op: Fill}, OK},
		{Request{Sequence: 4, Op: Status}, OK},
		{Request{Sequence: 5, Op: Leave, Seat: seat}, OK},
	} {
		q := row.request
		first, _ := l.Decide(s, q)
		if !first.Decided || first.Result != row.result {
			t.Fatal(q, first)
		}
		// Changing an argument conflicts. Changing an unused field makes
		// the request invalid, even if it projects to the saved argument.
		for _, field := range []struct {
			op   Operation
			edit func(*Request)
		}{
			{Fill, func(p *Request) { p.Pool ^= 1 << 31 }},
			{Join, func(p *Request) { p.Target.Pool ^= 1 << 31 }},
			{Join, func(p *Request) { p.Target.Slot ^= 1 << 31 }},
			{Join, func(p *Request) { p.Target.Generation ^= 1 << 63 }},
			{Leave, func(p *Request) { p.Seat.Room.Pool ^= 1 << 31 }},
			{Leave, func(p *Request) { p.Seat.Room.Slot ^= 1 << 31 }},
			{Leave, func(p *Request) { p.Seat.Room.Generation ^= 1 << 63 }},
			{Leave, func(p *Request) { p.Seat.Session.Slot ^= 1 << 31 }},
			{Leave, func(p *Request) { p.Seat.Session.Generation ^= 1 << 63 }},
			{Leave, func(p *Request) { p.Seat.Seat ^= 1 << 31 }},
			{Leave, func(p *Request) { p.Seat.Generation ^= 1 << 63 }},
		} {
			p := q
			field.edit(&p)
			want := Decision{Session: s, Sequence: q.Sequence, Result: Invalid}
			if q.Op == field.op {
				want.Result = Mismatch
			}
			if d, x := l.Decide(s, p); d != want || x != (Change{}) || p.Valid() != (q.Op == field.op) {
				t.Fatal(q, p, d, x, want)
			}
		}
		if d, x := l.Decide(s, q); d != first || x != (Change{}) {
			t.Fatal("lost original decision", q, d, x, first)
		}
	}
}

func TestSerialPlacement(t *testing.T) {
	// An observer alone must leave the default placement order intact.
	var changes []Change
	l, err := NewWithPolicy(9, []Pool{{3, 3}, {1, 1}}, func(p Policy) Policy {
		p.Changed = func(x Change) { changes = append(changes, x) }
		return p
	})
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
		if expected != (Change{}) {
			if len(changes) != 1 || changes[0] != expected {
				t.Fatal("committed change", expected, changes)
			}
			changes = changes[:0]
		} else if len(changes) != 0 {
			t.Fatal("unexpected change", changes)
		}
		for pool := range l.pools {
			checkCandidates(t, l, pool)
		}
		seen := map[Player]bool{}
		for i, c := range l.claims {
			m := c.seat.membership(Session{uint32(i), c.generation})
			if m != seats[c.player] || seen[c.player] {
				t.Fatal("index mismatch", c, m, seats[c.player])
			}
			if m != (Membership{}) {
				seen[c.player] = true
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
	foreign := b
	foreign.Session.Slot = a.Session.Slot
	do(2, Request{Op: Leave, Seat: foreign}, Unavailable, none)
	stale := b
	stale.Session.Generation++
	do(2, Request{Op: Leave, Seat: stale}, Unavailable, none)
	do(2, Request{Op: Leave, Seat: b}, OK, none)
	do(5, fill, OK, replacement)
	do(2, Request{Op: Leave, Seat: b}, Unavailable, none)
	do(5, Request{Op: Leave, Seat: replacement}, OK, none)
	do(4, Request{Op: Leave, Seat: seats[4]}, OK, none)
	do(6, fill, OK, seat(6, 0, 1, 1))
}

// Populate a three-by-three pool, then retire arbitrary occupants. Rank
// individual free places independently of the candidate index and traversal.
func TestRoomFirst(t *testing.T) {
	t.Run("default", func(t *testing.T) { checkRoomFirst(t, [3]uint64{}) })
	t.Run("preferLast", func(t *testing.T) { checkRoomFirst(t, [3]uint64{2, 1, 0}) })
	t.Run("preferFirst", func(t *testing.T) { checkRoomFirst(t, [3]uint64{0, 1, 2}) })
	t.Run("ties", func(t *testing.T) { checkRoomFirst(t, [3]uint64{math.MaxUint64, 1, 1}) })
}

func checkRoomFirst(t *testing.T, costs [3]uint64) {
	q := Request{Sequence: 1, Op: Fill}
	const full = 1<<9 - 1
	for occupied := 0; occupied <= full; occupied++ {
		count := func(slot uint32) int { return bits.OnesCount(uint(occupied >> (3 * slot) & 7)) }
		for grants := range 1 << 3 {
			var checks []Room
			var ranked []Candidate
			allow := func(p Player, id Room, creating bool) bool {
				if p != 10 {
					return true
				}
				if creating != (count(id.Slot) == 0) {
					t.Fatal("wrong creation flag", id, occupied)
				}
				checks = append(checks, id)
				return grants&(1<<id.Slot) != 0
			}
			var l *Lobby
			var err error
			if costs == [3]uint64{} {
				l, err = New(10, []Pool{{3, 3}}, allow)
			} else {
				granted := Require(func(c Candidate) bool { return allow(c.Player, c.Room, c.Occupied == 0) })
				price := Prefer(func(c Candidate) uint64 {
					if c.Player != 10 {
						return 0
					}
					ranked = append(ranked, c)
					return costs[c.Room.Slot]
				})
				l, err = NewWithPolicy(10, []Pool{{3, 3}}, granted, price)
			}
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
			for k := range 9 {
				if occupied&(1<<k) != 0 {
					continue
				}
				old := Session{uint32(k), 1}
				if x := l.Retire(old); x.Player != Player(k+1) || x.Before.Session != old {
					t.Fatal(k, x)
				}
				slot := uint32(k / 3)
				if grants&(1<<slot) == 0 {
					continue
				}
				id := Room{0, slot, 1}
				if count(slot) == 0 {
					id.Generation++
				}
				// Here only prospective rooms have generation two. The
				// scan already breaks ties by ascending room and seat.
				if best := want.Membership.Room; want.Result == OK && cmp.Or(
					cmp.Compare(id.Generation, best.Generation),
					cmp.Compare(costs[slot], costs[best.Slot]),
					cmp.Compare(count(best.Slot), count(slot)),
				) >= 0 {
					continue
				}
				want.Result = OK
				want.Membership = Membership{s, id, uint32(k % 3), 2}
			}
			var delta Change
			if want.Result == OK {
				delta = Change{Player: 10, After: want.Membership}
			}
			if got, x := l.Decide(s, q); got != want || x != delta {
				t.Fatalf("occupied %09b grants %03b: got %v %v, want %v %v", occupied, grants, got, x, want, delta)
			}
			if again, x := l.Decide(s, q); again != want || x != (Change{}) {
				t.Fatal("replay", again, x)
			}
			// Build the independent order of rooms that can compete.
			var order []Room
			for n := 2; n >= 0; n-- {
				if n == 0 && want.Membership.Room.Generation == 1 {
					break
				}
				for slot := range uint32(3) {
					if count(slot) != n {
						continue
					}
					id := Room{0, slot, 1}
					if n == 0 {
						id.Generation++
					}
					order = append(order, id)
				}
			}
			var prices []Candidate
			for i, id := range order {
				if grants&(1<<id.Slot) == 0 {
					continue
				}
				if costs != [3]uint64{} && (len(prices) != 0 || i+1 < len(order)) {
					n := uint32(count(id.Slot))
					prices = append(prices, Candidate{10, id, n, 3 - n})
				}
				if costs[id.Slot] == 0 {
					order = order[:i+1]
					break
				}
			}
			if !slices.Equal(checks, order) || !slices.Equal(ranked, prices) {
				t.Fatalf("checks %v, prices %v, want %v, %v", checks, ranked, order, prices)
			}
		}
	}
}

func TestSeatIndex(t *testing.T) {
	// Include the single leaf, exact words, and both sides of a change
	// in depth. With 65 seats the final seat is a direct child of the root.
	for _, n := range []int{1, 31, 32, 33, 63, 64, 65, 66, 127, 128, 129, 1023, 1024, 1025,
		4095, 4096, 4097, 4160, 4161, 32769} {
		l, err := New(n, []Pool{{1, n}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		p := &l.pools[0]
		r := &p.rooms[0]
		_, generations := p.places(0)
		generations[0] = math.MaxUint64 - 1
		fill := func(slot, seat int, gen, roomGen uint64) {
			s := Session{uint32(slot), gen}
			if l.Claim(s, Player(slot+1)) != OK {
				t.Fatal("claim", n, s)
			}
			want := Membership{s, Room{0, 0, roomGen}, uint32(seat), gen}
			if seat == 0 {
				want.Generation = math.MaxUint64
			}
			d, x := l.Decide(s, Request{Sequence: 1, Op: Fill})
			if d.Membership != want || x.After != want {
				t.Fatal(n, s, d, x, want)
			}
		}
		for i := range n {
			fill(i, i, 1, 1)
		}
		checkCandidates(t, l, 0)
		l.Retire(Session{0, 1})
		if p.first != 0 || r.exhausted != 1 {
			t.Fatal("final seat released", n)
		}
		// First expose each vacancy alone, then all of them together.
		for i := n - 1; i > 0; i-- {
			l.Retire(Session{uint32(i), 1})
			fill(i, i, 2, 1)
		}
		for i := n - 1; i > 0; i-- {
			l.Retire(Session{uint32(i), 2})
		}
		checkCandidates(t, l, 0)
		for i := 1; i < n; i++ {
			fill(i, i, 3, 2)
		}
		if n > 64 {
			// Open vacancies in different words. The player who just
			// left the highest seat returns first and must take seat 1.
			l.Retire(Session{1, 3})
			l.Retire(Session{uint32(n - 1), 3})
			checkCandidates(t, l, 0)
			fill(n-1, 1, 4, 2)
			fill(1, n-1, 4, 2)
		}
		checkCandidates(t, l, 0)
		if p.first != 0 || r.exhausted != 1 || int(r.count) != n-1 {
			t.Fatal("recreated room", n, r.count, r.exhausted)
		}
	}
}

func TestSeatTreeBounds(t *testing.T) {
	// Check both sides of every level change without allocating the rooms.
	check := func(n int) {
		words := vacancy.Words(n)
		width := 63*words + 1
		span := 1
		for span < n {
			span *= 64
		}
		layout := vacancy.New(words)
		base := int(layout)
		if width < n || width-63 >= n || base != (span-1)/63 || base < words || base > 64*words {
			t.Fatal(n, words, base, width)
		}
		// Check the two runs where the last deep leaf is followed by a
		// direct child of an earlier word. Padding can exceed MaxUint32.
		deep := 64*words + 1 - base
		for _, i := range []int{0, deep - 1, deep, n - 1, width - 1} {
			if i >= width {
				continue
			}
			want := base + i
			if i >= deep {
				want = words + (i - deep)
			}
			node := layout.At(words, i)
			if int(node) != want || i < n && int(layout.Rank(words, node)) != i {
				t.Fatal(n, i, node, want)
			}
		}
	}
	for size := 1; size <= 1<<30; size *= 64 {
		check(size)
		check(size + 1)
	}
	check(math.MaxUint32)
}

func TestExhaustedSeatInLiveRoom(t *testing.T) {
	var candidate Candidate
	l, _ := NewWithPolicy(2, []Pool{{1, 3}}, Require(func(c Candidate) bool {
		candidate = c
		return true
	}))
	a, b := Session{0, 1}, Session{1, 1}
	l.Claim(a, 1)
	l.Claim(b, 2)
	p := &l.pools[0]
	r := &p.rooms[0]
	_, generations := p.places(0)
	generations[0] = math.MaxUint64 - 1
	fill := Request{Sequence: 1, Op: Fill}
	last, _ := l.Decide(a, fill)
	neighbor, _ := l.Decide(b, fill)
	if last.Membership.Generation != math.MaxUint64 || neighbor.Membership.Seat != 1 || r.exhausted != 0 || p.first == 0 {
		t.Fatal(last, neighbor, r)
	}
	if x := l.Retire(a); x.Before != last.Membership || r.exhausted != 1 || p.first == 0 {
		t.Fatal(x, r)
	}
	next := Session{0, 2}
	if l.Claim(next, 3) != OK {
		t.Fatal("reclaim")
	}
	room := neighbor.Membership.Room
	d, x := l.Decide(next, Request{Sequence: 1, Op: Join, Target: room})
	want := Membership{next, room, 2, 1}
	if d.Membership != want || x.After != want || p.first != 0 || generations[2] != 1 {
		t.Fatal(d, x, r)
	}
	checkCandidates(t, l, 0)
	if stale := l.Retire(a); stale != (Change{}) || p.first != 0 {
		t.Fatal(stale, r)
	}
	if x := l.Retire(next); x.Before != want || p.first == 0 || r.exhausted != 1 {
		t.Fatal(x, r)
	}
	next.Generation++
	if l.Claim(next, 4) != OK {
		t.Fatal("reclaim")
	}
	d, _ = l.Decide(next, fill)
	if candidate != (Candidate{4, room, 1, 1}) || d.Membership.Seat != 2 {
		t.Fatal(candidate, d)
	}
}

func TestFinalCounters(t *testing.T) {
	l, _ := New(1, []Pool{{2, 1}}, nil)
	s := Session{0, 1}
	l.Claim(s, 1)
	p := &l.pools[0]
	p.rooms[0].generation = math.MaxUint64
	p.update(0, 0)
	last := &p.rooms[1]
	_, generations := p.places(1)
	generations[0] = math.MaxUint64 - 1
	final, _ := l.Decide(s, Request{Sequence: 1, Op: Fill})
	if final.Membership.Generation != math.MaxUint64 || last.exhausted != 0 || p.first != 0 {
		t.Fatal(final, last)
	}
	left, _ := l.Decide(s, Request{Sequence: 2, Op: Leave, Seat: final.Membership})
	if left.Result != OK || last.exhausted != 1 || p.first != 0 {
		t.Fatal(left, last)
	}
	l.claims[0].last.sequence = math.MaxUint64 - 1
	q := Request{Sequence: math.MaxUint64, Op: Fill}
	d, _ := l.Decide(s, q)
	if again, x := l.Decide(s, q); d.Result != PoolFull || again != d || x != (Change{}) {
		t.Fatal(d, again, x)
	}
	for n, want := range []Result{Invalid, OutOfOrder} {
		q.Sequence = uint64(n)
		if next, x := l.Decide(s, q); next.Decided || next.Result != want || x != (Change{}) {
			t.Fatal(next, x)
		}
	}
}
