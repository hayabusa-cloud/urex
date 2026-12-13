// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby_test

import (
	"testing"

	"code.hybscloud.com/urex/lobby"
)

func session(i uint32) lobby.Session { return lobby.Session{Slot: i, Generation: 1} }
func rooms(t testing.TB, n, r, s int) *lobby.Lobby {
	t.Helper()
	l, err := lobby.New(n, []lobby.Pool{{Rooms: r, Seats: s}, {Rooms: 1, Seats: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if l.Claim(session(uint32(i)), lobby.Player(i+1)) != lobby.OK {
			t.Fatal(i)
		}
	}
	return l
}

func TestLastSeat(t *testing.T) {
	for _, winner := range []uint32{0, 1} {
		l := rooms(t, 2, 1, 1)
		a, b := session(winner), session(1-winner)
		q := lobby.Request{Sequence: 1, Op: lobby.Fill}
		d, enter := l.Decide(a, q)
		if d.Result != lobby.OK || enter.After != d.Membership || enter.Player != lobby.Player(winner+1) {
			t.Fatal(d, enter)
		}
		full, delta := l.Decide(b, q)
		if !full.Decided || full.Result != lobby.PoolFull || delta != (lobby.Change{}) {
			t.Fatal(full)
		}
		if replay, x := l.Decide(a, q); replay != d || x != (lobby.Change{}) {
			t.Fatal(replay, x)
		}
		if x := l.Retire(a); x.Before != d.Membership || x.After != (lobby.Membership{}) {
			t.Fatal(x)
		}
		if again, x := l.Decide(b, q); again != full || x != (lobby.Change{}) {
			t.Fatal(again, x)
		}
		q.Sequence++
		fresh, _ := l.Decide(b, q)
		if fresh.Result != lobby.OK || fresh.Membership.Room.Generation == d.Membership.Room.Generation {
			t.Fatal(fresh)
		}
		stale := lobby.Request{Sequence: 3, Op: lobby.Leave, Seat: d.Membership}
		if rejected, x := l.Decide(b, stale); rejected.Result != lobby.Unavailable || x != (lobby.Change{}) {
			t.Fatal(rejected, x)
		}
		if status, _ := l.Decide(b, lobby.Request{Op: lobby.Status, Sequence: 4}); status.Membership != fresh.Membership {
			t.Fatal(status)
		}
	}
}

func TestLeaveRetainsClaim(t *testing.T) {
	l := rooms(t, 2, 1, 1)
	s, rival := session(0), session(1)
	l.Retire(rival)
	rival.Generation++
	d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill})
	leave := lobby.Request{Sequence: 2, Op: lobby.Leave, Seat: d.Membership}
	left, x := l.Decide(s, leave)
	if left.Result != lobby.OK || x != (lobby.Change{Player: 1, Before: d.Membership}) {
		t.Fatal(left, x)
	}
	if got := l.Claim(rival, 1); got != lobby.Conflict {
		t.Fatal("released player with seat", got)
	}
	if got, x := l.Decide(s, leave); got != left || x != (lobby.Change{}) {
		t.Fatal("lost leave decision", got, x)
	}
	rival.Generation++
	if l.Retire(s) != (lobby.Change{}) || l.Claim(rival, 1) != lobby.OK {
		t.Fatal("unseated retirement")
	}
}

func TestClaimAndLedger(t *testing.T) {
	l, err := lobby.New(2, []lobby.Pool{{Rooms: 1, Seats: 2}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := session(0), session(1)
	if l.Claim(a, 7) != lobby.OK || l.Claim(b, 7) != lobby.Conflict || l.Claim(b, 8) != lobby.StaleSession {
		t.Fatal("claim")
	}
	b.Generation++
	if l.Claim(b, 8) != lobby.OK {
		t.Fatal("replacement")
	}
	for i, tc := range []struct {
		n      uint64
		op     lobby.Operation
		want   lobby.Result
		commit bool
	}{
		{0, lobby.Fill, lobby.Invalid, false}, {2, lobby.Fill, lobby.OutOfOrder, false},
		{1, lobby.Fill, lobby.OK, true}, {1, lobby.Status, lobby.Mismatch, false},
		{2, lobby.Status, lobby.OK, true}, {1, lobby.Fill, lobby.OutOfOrder, false},
	} {
		d, _ := l.Decide(a, lobby.Request{Op: tc.op, Sequence: tc.n})
		if d.Result != tc.want || d.Decided != tc.commit {
			t.Fatal(i, d)
		}
	}
	l.Retire(a)
	if l.Claim(a, 7) != lobby.StaleSession {
		t.Fatal("resurrected")
	}
	newer := a
	newer.Generation++
	if l.Claim(newer, 7) != lobby.OK || l.Retire(a) != (lobby.Change{}) {
		t.Fatal("stale retire")
	}
	if d, _ := l.Decide(a, lobby.Request{Sequence: 1, Op: lobby.Fill}); d.Result != lobby.StaleSession {
		t.Fatal(d)
	}
	if d, _ := l.Decide(newer, lobby.Request{Sequence: 1, Op: lobby.Fill}); !d.Decided {
		t.Fatal(d)
	}
}

func TestEligibility(t *testing.T) {
	allowed := false
	l, err := lobby.New(1, []lobby.Pool{{Rooms: 1, Seats: 1}}, func(_ lobby.Player, _ lobby.Room, create bool) bool { return create && allowed })
	if err != nil {
		t.Fatal(err)
	}
	s := session(0)
	l.Claim(s, 1)
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	if d, _ := l.Decide(s, q); d.Result != lobby.Ineligible {
		t.Fatal(d)
	}
	allowed = true
	q.Sequence++
	if d, _ := l.Decide(s, q); d.Membership.Room.Generation != 1 {
		t.Fatal(d)
	}
}

func TestPolicyJoin(t *testing.T) {
	var grants, costs int
	allowed := false
	l, err := lobby.NewWithPolicy(2, []lobby.Pool{{Rooms: 2, Seats: 2}},
		lobby.Require(func(c lobby.Candidate) bool {
			grants++
			return c.Player == 7 && c.Occupied == 0 || c.Player == 8 && c.Occupied != 0 && allowed
		}),
		lobby.Prefer(func(lobby.Candidate) uint64 {
			costs++
			return 0
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	a, b := session(0), session(1)
	if l.Claim(a, 7) != lobby.OK || l.Claim(b, 8) != lobby.OK {
		t.Fatal("claim")
	}
	first, _ := l.Decide(a, lobby.Request{Sequence: 1, Op: lobby.Fill})
	q := lobby.Request{Sequence: 1, Op: lobby.Join, Target: first.Membership.Room}
	if d, x := l.Decide(b, q); d.Result != lobby.Ineligible || x != (lobby.Change{}) {
		t.Fatal(d, x)
	}
	allowed = true
	q.Sequence++
	d, x := l.Decide(b, q)
	if d.Result != lobby.OK || d.Membership.Room != q.Target || x.After != d.Membership {
		t.Fatal(d, x)
	}
	allowed = false
	again, x := l.Decide(b, lobby.Request{Sequence: 3, Op: lobby.Fill})
	if again.Membership != d.Membership || x != (lobby.Change{}) || grants != 3 || costs != 1 {
		t.Fatal(again, x, grants, costs)
	}
}
