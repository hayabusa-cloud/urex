// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby_test

import (
	"strconv"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex/lobby"
)

func cycle(l *lobby.Lobby, n uint64) {
	s := session(0)
	d, _ := l.Decide(s, lobby.Request{Sequence: n, Op: lobby.Fill})
	l.Decide(s, lobby.Request{Sequence: n, Op: lobby.Fill})
	leave, _ := l.Decide(s, lobby.Request{Sequence: n + 1, Op: lobby.Leave, Seat: d.Membership})
	if d.Result != lobby.OK || leave.Result != lobby.OK {
		panic("placement")
	}
}

// Leave the highest seat open in every room. Only the last room admits
// the returning player.
func lastGrant(t testing.TB, count, seats uint32) *lobby.Lobby {
	t.Helper()
	l, err := lobby.New(int(count*seats)+1, []lobby.Pool{{Rooms: int(count), Seats: int(seats)}}, func(p lobby.Player, r lobby.Room, _ bool) bool {
		return p != 1 || r.Slot == count-1
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := uint32(1); i <= count*seats; i++ {
		s := session(i)
		if l.Claim(s, lobby.Player(i+1)) != lobby.OK {
			t.Fatal(i)
		}
		if d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill}); d.Result != lobby.OK {
			t.Fatal(d)
		}
	}
	for i := seats; i <= count*seats; i += seats {
		if x := l.Retire(session(i)); x.Before.Seat != seats-1 || x.Before.Room.Slot != i/seats-1 {
			t.Fatal(i, x)
		}
	}
	if l.Claim(session(0), 1) != lobby.OK {
		t.Fatal("player claim")
	}
	return l
}

// Every room has one occupant except the last, which has two. Only
// one check should be needed, although the winner has the highest slot.
func preferredRoom(t testing.TB, count uint32) *lobby.Lobby {
	t.Helper()
	const seats = 3
	l := lastGrant(t, count, seats)
	for i := uint32(1); i < count; i++ {
		if x := l.Retire(session(i*seats - 1)); x.Before.Seat != seats-2 || x.Before.Room.Slot != i-1 {
			t.Fatal(i, x)
		}
	}
	return l
}

// One candidate room. Keep all but its last seat occupied.
func lastSeat(t testing.TB, seats int) *lobby.Lobby {
	t.Helper()
	l := rooms(t, seats, 1, seats)
	for i := 1; i < seats; i++ {
		d, _ := l.Decide(session(uint32(i)), lobby.Request{Sequence: 1, Op: lobby.Fill})
		if d.Result != lobby.OK || d.Membership.Seat != uint32(i-1) {
			t.Fatal(i, d)
		}
	}
	return l
}

// Check every room. The middle 62 tie the first offer on their base
// cost alone. Only the first and last rooms need the latency query.
func rankedRooms(t testing.TB, unit uint64, mode string) *lobby.Lobby {
	t.Helper()
	const count = 64
	admitted := func(c lobby.Candidate) bool { return c.Player == 1 && c.Available == 1 }
	delay := func(c lobby.Candidate) uint64 {
		if c.Room.Slot == 0 {
			return 2 * unit
		}
		return unit
	}
	allow := lobby.Handle(func(v cove.View[lobby.Candidate, invited]) bool { return admitted(v.Ctx) })
	quote := lobby.Handle(func(v cove.View[lobby.Candidate, latency]) uint64 { return delay(v.Ctx) })
	var check, price lobby.Middleware
	switch mode {
	case "direct":
		check, price = lobby.Require(admitted), lobby.Prefer(delay)
	case "bound":
		check, price = lobby.RequireOp(invited{}, allow), lobby.PreferOp(latency{}, quote)
	case "effect":
		invite := kont.ExprPerform(invited{})
		ping := kont.ExprPerform(latency{})
		check = lobby.RequireEffects(func(lobby.Candidate) kont.Expr[bool] { return invite }, allow)
		price = lobby.PreferEffects(func(lobby.Candidate) kont.Expr[uint64] { return ping }, quote)
	default:
		t.Fatal(mode)
	}
	base := lobby.Prefer(func(c lobby.Candidate) uint64 {
		if c.Room.Slot == 0 || c.Room.Slot == count-1 {
			return 0
		}
		return 2 * unit
	})
	l, err := lobby.NewWithPolicy(1, []lobby.Pool{{Rooms: count, Seats: 1}}, check, base, price)
	if err != nil {
		t.Fatal(err)
	}
	if l.Claim(session(0), 1) != lobby.OK {
		t.Fatal("claim")
	}
	return l
}

func TestPolicyUnits(t *testing.T) {
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	for _, unit := range []uint64{1, 1000} {
		d, x := rankedRooms(t, unit, "direct").Decide(session(0), q)
		if d.Result != lobby.OK || d.Membership.Room.Slot != 63 {
			t.Fatal(unit, d, x)
		}
		for _, mode := range []string{"effect", "bound"} {
			e, y := rankedRooms(t, unit, mode).Decide(session(0), q)
			if e != d || y != x {
				t.Fatal(mode, unit, d, x, e, y)
			}
		}
	}
}

func TestDecisionAllocs(t *testing.T) {
	check := func(name string, l *lobby.Lobby) {
		t.Helper()
		n := uint64(1)
		if got := testing.AllocsPerRun(100, func() { cycle(l, n); n += 2 }); got != 0 {
			t.Errorf("%s used %g allocations per cycle", name, got)
		}
	}
	check("Decision", rooms(t, 1, 8, 4))
	check("LastGrant", lastGrant(t, 64, 16))
	check("PreferredRoom", preferredRoom(t, 4096))
	check("LastSeat", lastSeat(t, 32769))
	for _, mode := range []string{"direct", "bound"} {
		check(mode+"/ms", rankedRooms(t, 1, mode))
		check(mode+"/us", rankedRooms(t, 1000, mode))
	}
	// The interpreter can allocate when boxing a large reply as kont.Resumed.
	check("effect/ms", rankedRooms(t, 1, "effect"))
}

func BenchmarkDecision(b *testing.B) {
	benchmarkDecision(b, rooms(b, 1, 8, 4))
}

func BenchmarkLastGrant(b *testing.B) {
	benchmarkDecision(b, lastGrant(b, 64, 16))
}

func BenchmarkPolicy(b *testing.B) {
	for _, scale := range []struct {
		name string
		unit uint64
	}{{"ms", 1}, {"us", 1000}} {
		for _, mode := range []string{"direct", "effect", "bound"} {
			b.Run(mode+"/"+scale.name, func(b *testing.B) {
				benchmarkDecision(b, rankedRooms(b, scale.unit, mode))
			})
		}
	}
}

func BenchmarkPreferredRoom(b *testing.B) {
	for _, count := range []int{1, 64, 4096} {
		b.Run("rooms="+strconv.Itoa(count), func(b *testing.B) {
			benchmarkDecision(b, preferredRoom(b, uint32(count)))
		})
	}
}

func BenchmarkLastSeat(b *testing.B) {
	for _, seats := range []int{32, 1024, 32768, 32769} {
		b.Run("seats="+strconv.Itoa(seats), func(b *testing.B) {
			benchmarkDecision(b, lastSeat(b, seats))
		})
	}
}

func benchmarkDecision(b *testing.B, l *lobby.Lobby) {
	n := uint64(1)
	b.ReportAllocs()
	for b.Loop() {
		cycle(l, n)
		n += 2
	}
}
