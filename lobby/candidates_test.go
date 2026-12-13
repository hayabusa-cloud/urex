// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import (
	"math"
	"testing"
)

// Reconstruct ownership from the claims, then check the physical words
// and both candidate traversals against that independent view.
func checkCandidates(t *testing.T, l *Lobby, pool int) {
	t.Helper()
	p := &l.pools[pool]
	n := int(p.capacity)
	taken := make([]bool, len(p.rooms)*n)
	for i, c := range l.claims {
		m := c.seat
		if m.generation == 0 || int(m.room.Pool) != pool {
			continue
		}
		_, generations := p.places(m.room.Slot)
		k := int(m.room.Slot)*n + int(m.number)
		if c.player == 0 || p.rooms[m.room.Slot].generation != m.room.Generation ||
			generations[m.number] != m.generation || taken[k] {
			t.Fatal("invalid or duplicate seat", i, m)
		}
		taken[k] = true
	}
	byCount := make([][]uint32, p.capacity)
	for i, r := range p.rooms {
		full, generations := p.places(uint32(i))
		occupied := taken[i*n : (i+1)*n]
		checkSeatWords(t, full, generations, occupied)
		var count, exhausted uint32
		for j, gen := range generations {
			if occupied[j] {
				count++
			} else if gen == math.MaxUint64 {
				exhausted++
			}
		}
		if count != r.count || exhausted != r.exhausted {
			t.Fatal("occupancy", i, count, exhausted, r)
		}
		allowed := count > 0 && r.open || count == 0 && r.generation < math.MaxUint64
		if allowed && count+exhausted < p.capacity {
			byCount[count] = append(byCount[count], uint32(i+1))
		} else if r.height != 0 {
			t.Fatal("unavailable candidate", i, r)
		}
	}
	var want []uint32
	for i := len(byCount) - 1; i >= 0; i-- {
		want = append(want, byCount[i]...)
	}
	next := p.first
	visited := make([]bool, len(p.rooms))
	var walk func(uint32) int
	walk = func(id uint32) int {
		if id == 0 {
			return 0
		}
		if visited[id-1] {
			t.Fatal("cycle or duplicate", id)
		}
		visited[id-1] = true
		r := &p.rooms[id-1]
		left := walk(r.child[0])
		if len(want) == 0 || id != want[0] || next != id {
			t.Fatal("order", id, next, want)
		}
		want, next = want[1:], r.next
		right := walk(r.child[1])
		height := 1 + max(left, right)
		if left > right+1 || right > left+1 || int(r.height) != height {
			t.Fatal("balance", id, left, right, r.height)
		}
		return height
	}
	walk(p.root)
	if len(want) != 0 || next != 0 {
		t.Fatal("incomplete traversal", want, next)
	}
}

// Number leaves as we visit them, independently of the index's wrap.
func checkSeatWords(t *testing.T, full, generations []uint64, occupied []bool) {
	t.Helper()
	seat := 0
	var visit func(int) bool
	visit = func(node int) bool {
		if node >= len(full) {
			i := seat
			seat++
			return i < len(occupied) && (occupied[i] || generations[i] == math.MaxUint64)
		}
		var want uint64
		for bit := range 64 {
			if visit(64*node + 1 + bit) {
				want |= 1 << bit
			}
		}
		if full[node] != want {
			t.Fatalf("word %d = %016x, want %016x", node, full[node], want)
		}
		return want == math.MaxUint64
	}
	visit(0)
}

func TestCandidateTransitions(t *testing.T) {
	const rooms, seats = 64, 4
	l, err := New(rooms*seats, []Pool{{rooms, seats}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkCandidates(t, l, 0)
	for gen := uint64(1); gen <= 3; gen++ {
		for i := range rooms * seats {
			s := Session{uint32(i), gen}
			if l.Claim(s, Player(i+1)) != OK {
				t.Fatal(s)
			}
			d, _ := l.Decide(s, Request{Sequence: 1, Op: Fill})
			if d.Result != OK || d.Membership.Room != (Room{0, uint32(i / seats), gen}) {
				t.Fatal("fill", s, d)
			}
			checkCandidates(t, l, 0)
		}
		// Leave one vacancy in every room. Close in one permutation,
		// then reopen half in another before retiring the rest.
		for i := range rooms {
			l.Retire(Session{uint32(i * seats), gen})
			checkCandidates(t, l, 0)
		}
		for i := range rooms + rooms/2 {
			slot, open := (i*37)%rooms, i >= rooms
			if open {
				slot = (i * 19) % rooms
			}
			id := Room{0, uint32(slot), gen}
			if !l.SetOpen(id, open) || !l.SetOpen(id, open) {
				t.Fatal("set open", id, open)
			}
			checkCandidates(t, l, 0)
		}
		for i := range rooms * seats {
			slot := (i * 97) % (rooms * seats)
			if slot%seats != 0 {
				l.Retire(Session{uint32(slot), gen})
				checkCandidates(t, l, 0)
			}
		}
	}
}

func TestJoinChangesPreference(t *testing.T) {
	l, _ := New(3, []Pool{{2, 3}}, nil)
	a, b, c := Session{0, 1}, Session{1, 1}, Session{2, 1}
	l.Claim(a, 1)
	l.Claim(b, 2)
	l.Claim(c, 3)
	fill := Request{Sequence: 1, Op: Fill}
	first, _ := l.Decide(a, fill)
	l.SetOpen(first.Membership.Room, false)
	second, _ := l.Decide(b, fill)
	l.SetOpen(first.Membership.Room, true)
	p := &l.pools[0]
	if p.first != 1 || second.Membership.Room.Slot != 1 {
		t.Fatal("initial tie", first, second)
	}
	d, _ := l.Decide(c, Request{Sequence: 1, Op: Join, Target: second.Membership.Room})
	if d.Result != OK || p.first != 2 {
		t.Fatal("promote second room", d)
	}
	checkCandidates(t, l, 0)
	left, _ := l.Decide(c, Request{Sequence: 2, Op: Leave, Seat: d.Membership})
	if left.Result != OK || p.first != 1 {
		t.Fatal("restore tie", left)
	}
	checkCandidates(t, l, 0)
	fill.Sequence = 3
	if next, _ := l.Decide(c, fill); next.Membership.Room != first.Membership.Room {
		t.Fatal("fill after tie", next)
	}
}

func TestLastRoomGeneration(t *testing.T) {
	l, _ := New(2, []Pool{{2, 3}}, nil)
	p := &l.pools[0]
	p.rooms[0].generation = math.MaxUint64 - 1
	a, b := Session{0, 1}, Session{1, 1}
	l.Claim(a, 1)
	l.Claim(b, 2)
	id := Room{0, 0, math.MaxUint64}
	d, _ := l.Decide(a, Request{Sequence: 1, Op: Fill})
	e, _ := l.Decide(b, Request{Sequence: 1, Op: Join, Target: id})
	if d.Membership.Room != id || e.Membership.Room != id {
		t.Fatal(d, e)
	}
	checkCandidates(t, l, 0)
	l.Retire(a)
	checkCandidates(t, l, 0)
	l.Retire(b)
	checkCandidates(t, l, 0)
	a.Generation++
	l.Claim(a, 1)
	if next, _ := l.Decide(a, Request{Sequence: 1, Op: Fill}); next.Membership.Room != (Room{0, 1, 1}) {
		t.Fatal(next)
	}
}
