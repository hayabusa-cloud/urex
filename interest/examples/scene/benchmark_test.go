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

func TestPreparedProjectionAllocs(t *testing.T) {
	if n := testing.AllocsPerRun(100, projection(t)); n != 0 {
		t.Fatal(n)
	}
	if n := testing.AllocsPerRun(100, checkpoint(t, 65)); n != 0 {
		t.Fatal("sparse checkpoint", n)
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
