// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby_test

import (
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
// the returning player, so every cycle must evaluate the entire pool.
func lastGrant(t testing.TB) *lobby.Lobby {
	t.Helper()
	const count, seats = 64, 16
	l, err := lobby.New(count*seats+1, []lobby.Pool{{Rooms: count, Seats: seats}}, func(p lobby.Player, r lobby.Room, _ bool) bool {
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
	for i := uint32(seats); i <= count*seats; i += seats {
		if x := l.Retire(session(i)); x.Before.Seat != seats-1 || x.Before.Room.Slot != i/seats-1 {
			t.Fatal(i, x)
		}
	}
	if l.Claim(session(0), 1) != lobby.OK {
		t.Fatal("player claim")
	}
	return l
}

func TestDecisionAllocs(t *testing.T) {
	for _, l := range []*lobby.Lobby{rooms(t, 1, 8, 4), lastGrant(t)} {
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
	benchmarkDecision(b, lastGrant(b))
}

func benchmarkDecision(b *testing.B, l *lobby.Lobby) {
	n := uint64(1)
	b.ReportAllocs()
	for b.Loop() {
		cycle(l, n)
		n += 2
	}
}
