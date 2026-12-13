// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import (
	"strconv"
	"testing"
)

func projection(t testing.TB) func() {
	w := world(t, Config{2, 1, 1, 1})
	return preparedUpdate(t, w, actor(2, 1, true, 0))
}

func checkpoint(t testing.TB, n int) func() {
	actors := sparseActors(n)
	w := seated(t, Config{2, 1, 1, 1}, actors)
	// A change outside the region carries both visible rows unchanged.
	return preparedUpdate(t, w, actors[1])
}

func preparedUpdate(t testing.TB, w *World[int, int], a Actor) func() {
	v := attach(t, w, 1, allow)
	reach(t, v, w.Revision())
	return func() {
		a.Data[0]++
		if err := w.Update(a); err != nil {
			panic(err)
		}
		for n := 0; v.Position().Revision != w.Revision(); n++ {
			if err := v.Step(); err != nil || n > 100 {
				panic("projection stalled")
			}
		}
	}
}

// Isolate seat history and one reader at the replay limit. Publishing a
// newly visible actor to a receiver can separately cost its payload size.
func preparedSeatCycle(t testing.TB, size int) func() {
	a := actor(2, 1, true, 2)
	a.Data = make([]byte, size)
	w := seated(t, Config{2, 1, 1, size}, []Actor{actor(1, 0, true, 1), a})
	s := openSource(t, w, 1)
	t.Cleanup(func() { s.Release(s.cut) })
	member := 2
	return func() {
		if v, err := w.Leave(2, member); err != nil || v != nil {
			panic("unexpected departure")
		}
		member++
		if err := w.Seat(2, 1, member); err != nil {
			panic(err)
		}
		for range 2 {
			s.Release(s.cut)
			if _, err := s.Next(s.cut); err != nil {
				panic(err)
			}
		}
		if w.seats[s.base+1].member != member {
			panic("stale membership")
		}
	}
}

func TestPreparedProjectionAllocs(t *testing.T) {
	if n := testing.AllocsPerRun(100, preparedTurnover(t, 4096)); n != 0 {
		t.Fatal("seat turnover", n)
	}
	if n := testing.AllocsPerRun(100, projection(t)); n != 0 {
		t.Fatal(n)
	}
	if n := testing.AllocsPerRun(100, checkpoint(t, 65)); n != 0 {
		t.Fatal("sparse checkpoint", n)
	}
	if n := testing.AllocsPerRun(100, preparedSeatCycle(t, 65536)); n != 0 {
		t.Fatal("seat replay", n)
	}
}

func BenchmarkSeatReplay(b *testing.B) {
	for _, size := range []int{1, 65536} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			step := preparedSeatCycle(b, size)
			b.ReportAllocs()
			for b.Loop() {
				step()
			}
		})
	}
}

// The departing actor has no view. Vary only the number of view slots.
func preparedTurnover(t testing.TB, views int) func() {
	w := seated(t, Config{1, views, 1, 1}, []Actor{actor(1, 0, true, 1)})
	member := 1
	return func() {
		if v, err := w.Leave(1, member); err != nil || v != nil {
			panic("unexpected departure")
		}
		member++
		if err := w.Seat(1, 1, member); err != nil {
			panic(err)
		}
	}
}

func BenchmarkSeatTurnover(b *testing.B) {
	for _, views := range []int{1, 64, 4096} {
		b.Run(strconv.Itoa(views), func(b *testing.B) {
			step := preparedTurnover(b, views)
			b.ReportAllocs()
			for b.Loop() {
				step()
			}
		})
	}
}

func BenchmarkRoomProjection(b *testing.B) {
	step := projection(b)
	b.ReportAllocs()
	for b.Loop() {
		step()
	}
}

func BenchmarkCheckpoint(b *testing.B) {
	for _, n := range []int{64, 4097} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			step := checkpoint(b, n)
			b.ReportAllocs()
			for b.Loop() {
				step()
			}
		})
	}
}
