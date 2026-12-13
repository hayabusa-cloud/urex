// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby_test

import (
	"strconv"
	"testing"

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

func TestDecisionAllocs(t *testing.T) {
	for _, l := range []*lobby.Lobby{rooms(t, 1, 8, 4), lastGrant(t, 64, 16), preferredRoom(t, 4096), lastSeat(t, 32769)} {
		n := uint64(1)
		if got := testing.AllocsPerRun(100, func() { cycle(l, n); n += 2 }); got != 0 {
			t.Fatal(l.Capacity(), got)
		}
	}
}

func BenchmarkDecision(b *testing.B) {
	benchmarkDecision(b, rooms(b, 1, 8, 4))
}

func BenchmarkLastGrant(b *testing.B) {
	benchmarkDecision(b, lastGrant(b, 64, 16))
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
