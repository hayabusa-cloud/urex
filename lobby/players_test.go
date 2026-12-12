// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import (
	"math"
	"testing"
)

func TestPlayerPromotion(t *testing.T) {
	// Each successive player follows one more right edge. The last lookup
	// must compare a resident after using all 64 bits.
	var chain [65]Player
	chain[64] = math.MaxUint64
	for i := range 64 {
		chain[i] = chain[64] ^ (1 << i)
	}
	for _, players := range [][]Player{chain[:], {4, 8, 1, 5, 10, 7, 3, 2, 6, 16, 12}} {
		for _, drop := range players {
			checkPromotion(t, players, drop)
		}
	}
}

func checkPromotion(t *testing.T, players []Player, drop Player) {
	t.Helper()
	n := len(players)
	l, err := New(n+1, []Pool{{1, n}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	live := make(map[Player]Decision)
	q := Request{Sequence: 1, Op: Fill}
	seat := func(p Player, s Session) {
		if got := l.Claim(s, p); got != OK {
			t.Fatal(p, s, got)
		}
		d, x := l.Decide(s, q)
		if !d.Decided || d.Result != OK || d.Membership.Session != s || x != (Change{Player: p, After: d.Membership}) {
			t.Fatal(p, d, x)
		}
		live[p] = d
	}
	for i, p := range players {
		seat(p, Session{uint32(n - 1 - i), 1})
	}
	// Check paths without using playerLink, then exercise lookup through
	// duplicate claims. A conflict consumes only the rival's generation.
	rival := Session{Slot: uint32(n)}
	check := func() {
		seen := make(map[Player]bool)
		var walk func(uint32, Player, Player)
		walk = func(id uint32, prefix, mask Player) {
			if id == 0 {
				return
			}
			c := &l.claims[id-1]
			p := c.player
			d, ok := live[p]
			if !ok || seen[p] || d.Session.Slot != id-1 || p&mask != prefix {
				t.Fatalf("drop %x, unexpected player %x at link %d, prefix %x/%x", drop, p, id, prefix, mask)
			}
			seen[p] = true
			bit := mask + 1
			if bit == 0 && c.children != [2]uint32{} {
				t.Fatal("excess depth", p)
			}
			walk(c.children[0], prefix, mask|bit)
			walk(c.children[1], prefix|bit, mask|bit)
		}
		walk(l.players, 0, 0)
		if len(seen) != len(live) {
			t.Fatal("lost player", drop, len(seen), len(live))
		}
		for p, want := range live {
			rival.Generation++
			if l.Claim(rival, p) != Conflict || l.Claim(rival, 9) != StaleSession {
				t.Fatal("duplicate or reused generation", drop, p)
			}
			got, x := l.Decide(want.Session, q)
			m := want.Membership
			place := l.pools[0][0].seats[m.Seat]
			if got != want || x != (Change{}) || place.claim != m.Session.Slot+1 || place.generation != m.Generation {
				t.Fatal("changed survivor", drop, p, got, want, x, place)
			}
		}
	}
	check()
	old := live[drop]
	if x := l.Retire(old.Session); x != (Change{Player: drop, Before: old.Membership}) {
		t.Fatal(drop, x)
	}
	delete(live, drop)
	check()
	next := old.Session
	next.Generation++
	seat(drop, next)
	if l.Retire(old.Session) != (Change{}) {
		t.Fatal("stale retirement", drop)
	}
	check()
}
