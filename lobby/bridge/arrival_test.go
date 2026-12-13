// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"strconv"
	"testing"

	"code.hybscloud.com/urex/lobby"
)

// The reference order ignores the arrival bits, including during Stop.
func TestOriginSelection(t *testing.T) {
	var empty Owner
	if empty.Step(nil) {
		t.Fatal("empty owner made progress")
	}
	for _, count := range []int{1, 2, 63, 64, 65, 127, 128, 129} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			b := owner(t, count, 2, 2)
			cursor := 0
			step := func() bool {
				for k := range count {
					i := (cursor + k) % count
					o := b.Origin(i)
					n := o.answered.Load()
					if n == o.published.Load() {
						continue
					}
					cursor = (i + 1) % count
					if !b.Step(nil) || o.answered.Load() != n+1 || b.next != cursor {
						t.Fatalf("wanted origin %d ticket %d, cursor %d", i, n, b.next)
					}
					return true
				}
				if b.Step(nil) || b.next != cursor {
					t.Fatal("idle pass moved cursor", cursor, b.next)
				}
				for i := range b.arrivals {
					if b.arrivals[i].marks.Load() != 0 {
						t.Fatal("stale marks after idle", i)
					}
				}
				return false
			}

			// Start at the last origin. Mix sparse arrivals with a full
			// rotation where each origin has more than one ticket.
			for i := count - 1; i >= 0; i-- {
				o := b.Origin(i)
				for j := range 2 {
					if _, err := o.Claim(lobby.Player(2*i + j + 1)); err != nil {
						t.Fatal(err)
					}
				}
				if i%3 == 0 || i == count-1 {
					step()
				}
			}
			for i := range count {
				b.Origin(i).Stop()
				if i%5 == 0 {
					step()
				}
			}
			for step() {
			}
			for i := range count {
				o := b.Origin(i)
				for o.Step(take) {
				}
				if !o.Settled() {
					t.Fatal("unsettled origin", i)
				}
			}
		})
	}
}

func TestArrivalDuringClear(t *testing.T) {
	b := owner(t, 65, 1, 1)
	o := b.Origin(63)
	// Start with a stale mark. Publish between the owner's first empty
	// observation and the clear, while the publisher can reuse that mark.
	o.announce()
	n := o.answered.Load()
	if n != o.published.Load() {
		t.Fatal("expected empty FIFO")
	}
	for _, i := range []int{63, 0, 64} {
		a := b.Origin(i)
		s, err := a.Claim(lobby.Player(i + 1))
		if err != nil {
			t.Fatal(err)
		}
		a.Retire(s)
	}
	if !o.recheck(n) {
		t.Fatal("missed publication")
	}
	select {
	case <-b.Ready():
	default:
		t.Fatal("no wake")
	}
	// One wake must suffice for all requests, including the backlogs.
	for want := uint64(1); want <= 2; want++ {
		for _, i := range []int{0, 63, 64} {
			a := b.Origin(i)
			if !b.Step(nil) || a.answered.Load() != want || !a.Step(take) {
				t.Fatal("lost or reordered ticket", i, want)
			}
		}
	}
	if b.Step(nil) || !o.Settled() || !b.Origin(0).Settled() || !b.Origin(64).Settled() {
		t.Fatal("incomplete drain")
	}

	// A delayed mark after drain must not replay a ticket or consume
	// the next publication's wake.
	o.announce()
	if b.Step(nil) {
		t.Fatal("stale mark replayed a ticket")
	}
	if _, err := o.Claim(4); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.Ready():
	default:
		t.Fatal("missing wake after idle")
	}
	if !b.Step(nil) || !o.Step(take) {
		t.Fatal("missed fresh claim")
	}
	o.Stop()
	if !b.Step(nil) || !o.Step(take) || !o.Settled() {
		t.Fatal("fresh claim did not retire")
	}
}

// The control scans the same FIFO positions and runs the same owner
// transition. Its publishers leave the arrival index disabled.
func (b *Owner) scanStep(change func(lobby.Change)) bool {
	for range b.origins {
		o := b.Origin(b.next)
		b.next = (b.next + 1) % len(b.origins)
		if n := o.answered.Load(); n != o.published.Load() {
			b.answer(o, n, change)
			return true
		}
	}
	return false
}

// Each turn answers one Status, delivers it and posts its successor.
// Sparse confirms idle before reposting. Busy keeps all origins active.
func originTurns(t testing.TB, count int, sparse, scan bool) func() {
	b := owner(t, count, 1, 1)
	step := b.Step
	if scan {
		step = b.scanStep
		for i := range count {
			b.Origin(i).shift = directOrigin
		}
	}
	first := 0
	if sparse {
		first = count - 1
	}
	sessions := make([]lobby.Session, count)
	for i := first; i < count; i++ {
		o := b.Origin(i)
		s, err := o.Claim(lobby.Player(i + 1))
		if err != nil || !step(nil) || !o.Step(take) {
			t.Fatal("claim", i, err)
		}
		sessions[i] = s
	}
	q := lobby.Request{Sequence: 1, Op: lobby.Status}
	for i := first; i < count; i++ {
		if err := b.Origin(i).Submit(sessions[i], q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for i := first; i < count; i++ {
			b.Origin(i).Stop()
		}
		for step(nil) {
		}
		for i := first; i < count; i++ {
			o := b.Origin(i)
			for o.Step(take) {
			}
			if !o.Settled() {
				t.Fatal("retirement", i)
			}
		}
	})
	i := first
	q.Sequence++
	accept := func(d lobby.Decision) bool {
		if !d.Decided || d.Result != lobby.OK || d.Session != sessions[i] || d.Sequence+1 != q.Sequence {
			panic("wrong status")
		}
		return true
	}
	return func() {
		o := b.Origin(i)
		if !step(nil) || !o.Step(accept) || (sparse && step(nil)) || o.Submit(sessions[i], q) != nil {
			panic("incomplete owner turn")
		}
		i++
		if i == count {
			i = first
			q.Sequence++
		}
	}
}

func TestOriginTurnAllocations(t *testing.T) {
	for _, sparse := range []bool{true, false} {
		run := originTurns(t, 65, sparse, false)
		if n := testing.AllocsPerRun(130, run); n != 0 {
			t.Fatal("allocations", sparse, n)
		}
	}
}

func BenchmarkOrigins(b *testing.B) {
	for _, workload := range []string{"sparse", "busy"} {
		for _, count := range []int{2, 64, 4097} {
			for _, index := range []string{"bits", "scan"} {
				b.Run(workload+"/"+strconv.Itoa(count)+"/"+index, func(b *testing.B) {
					run := originTurns(b, count, workload == "sparse", index == "scan")
					b.ReportAllocs()
					for b.Loop() {
						run()
					}
				})
			}
		}
	}
}
