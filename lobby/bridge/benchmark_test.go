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

func roundTrip(t testing.TB) func() {
	b := owner(t, 2, 1, 1)
	o := b.Origin(0)
	s, err := o.Claim(1)
	if err != nil {
		t.Fatal(err)
	}
	b.Step(nil)
	o.Step(take)
	t.Cleanup(func() { o.Stop(); b.Step(nil); o.Step(take) })
	q := lobby.Request{Op: lobby.Fill}
	return func() {
		q.Sequence++
		if o.Submit(s, q) != nil || !b.Step(nil) || !o.Step(take) {
			panic("incomplete round trip")
		}
	}
}

func TestBridgeAllocations(t *testing.T) {
	if n := testing.AllocsPerRun(100, roundTrip(t)); n != 0 {
		t.Fatal(n)
	}
}

func TestStalledOfferAllocations(t *testing.T) {
	b := owner(t, 1, 2, 2)
	o := b.Origin(0)
	slow, _ := o.Claim(1)
	fast, _ := o.Claim(2)
	if !b.Step(nil) || !b.Step(nil) || !o.Step(take) || !o.Step(take) {
		t.Fatal("claims")
	}
	offer := func(d lobby.Decision) bool { return d.Session == fast }
	q := lobby.Request{Sequence: 1, Op: lobby.Status}
	if o.Submit(slow, q) != nil || !b.Step(nil) || !o.Step(offer) {
		t.Fatal("park")
	}
	// Each new answer waits behind the same stalled reply for one turn.
	if n := testing.AllocsPerRun(100, func() {
		o.Recheck()
		if !o.Runnable() || o.Submit(fast, q) != nil || !b.Step(nil) ||
			!o.Step(offer) || !o.Runnable() || !o.Step(offer) || o.Runnable() {
			panic("incomplete exchange")
		}
		q.Sequence++
	}); n != 0 {
		t.Fatal(n)
	}
	o.Stop()
	for b.Step(nil) {
		o.Step(take)
	}
	if !o.Settled() {
		t.Fatal("outstanding offer")
	}
}

func TestSaturatedOriginAllocs(t *testing.T) {
	b := owner(t, 1, 2, 1)
	o := b.Origin(0)
	if _, err := o.Claim(1); err != nil {
		t.Fatal(err)
	}
	if n := testing.AllocsPerRun(100, func() {
		if _, err := o.Claim(2); err == nil {
			panic("capacity")
		}
	}); n != 0 {
		t.Fatal(n)
	}
	o.Stop()
	for b.Step(nil) {
	}
	for o.Step(take) {
	}
	if !o.Settled() {
		t.Fatal("outstanding charge")
	}
}

func BenchmarkBridge(b *testing.B) {
	run := roundTrip(b)
	b.ReportAllocs()
	for b.Loop() {
		run()
	}
}

// Resolve a full interval of commands and retirements. Each command uses
// the reverse slot order. Both layouts must recover the same slot and
// exchange before any lobby work. Publication is outside this measurement.
func BenchmarkTicket(b *testing.B) {
	type direct struct {
		slot   uint32
		retire bool
	}
	for _, depth := range []int{128, 4096, 32769} {
		o := Origin{slots: make([]slot, depth), exchanges: make([]exchange, depth), order: newTicketOrder(2 * depth)}
		wide := make([]direct, 2*depth)
		for i := range depth {
			j := depth - 1 - i
			o.slots[j].pending = credit(i + 1)
			o.exchanges[i].slot = uint32(j)
			wide[i] = direct{slot: uint32(j)}
			wide[depth+i] = direct{slot: uint32(i), retire: true}
		}
		for i := range wide {
			o.order.put(uint64(i), uint64(i))
		}
		check := func(pos int, slot uint32, e *exchange) int {
			if pos < depth {
				if int(slot) != depth-1-pos || e != &o.exchanges[pos] {
					panic("wrong exchange")
				}
			} else if int(slot) != pos-depth || e != nil {
				panic("wrong retirement")
			}
			if pos+1 == len(wide) {
				return 0
			}
			return pos + 1
		}
		name := strconv.Itoa(depth) + "/"
		b.Run(name+"charge", func(b *testing.B) {
			b.ReportAllocs()
			want := 0
			for n := uint64(0); b.Loop(); n++ {
				i, e := o.resolve(o.order.get(n))
				want = check(want, i, e)
			}
		})
		b.Run(name+"slot", func(b *testing.B) {
			b.ReportAllocs()
			want := 0
			for n := uint64(0); b.Loop(); n++ {
				item := wide[n%uint64(len(wide))]
				var e *exchange
				if !item.retire {
					e = o.exchange(o.slots[item.slot].pending)
				}
				want = check(want, item.slot, e)
			}
		})
	}
}

// Keep all but the last slot occupied across claim and retirement cycles.
func claimCycle(t testing.TB, slots int) func() {
	b := owner(t, 1, slots, 1)
	o := b.Origin(0)
	grant := func(i int) lobby.Session {
		s, err := o.Claim(lobby.Player(i + 1))
		if err != nil || int(s.Slot) != i || !b.Step(nil) || !o.Step(take) || o.lookup(s) == nil {
			panic("missing grant")
		}
		return s
	}
	for i := range slots - 1 {
		grant(i)
	}
	t.Cleanup(func() {
		o.Stop()
		for b.Step(nil) {
			o.Step(take)
		}
		if !o.Settled() {
			t.Fatal("outstanding claim")
		}
	})
	return func() {
		o.Retire(grant(slots - 1))
		if !b.Step(nil) || !o.Step(take) || o.Pending() {
			panic("missing retirement")
		}
	}
}

func TestClaimAllocations(t *testing.T) {
	if n := testing.AllocsPerRun(100, claimCycle(t, 65)); n != 0 {
		t.Fatal(n)
	}
}

func BenchmarkClaim(b *testing.B) {
	for _, slots := range []int{1, 4097} {
		b.Run(strconv.Itoa(slots), func(b *testing.B) {
			run := claimCycle(b, slots)
			b.ReportAllocs()
			for b.Loop() {
				run()
			}
		})
	}
}

// Use the same claims, retirement order and acknowledgments in both cases.
// Only the stop strategy differs. Reopen the fixture after full settlement
// to keep construction out of the measurement.
func stopCycle(t testing.TB, slots, open int, stop func(*Origin)) func() {
	t.Helper()
	b := owner(t, 1, slots, 1)
	o := b.Origin(0)
	return func() {
		for i := range open {
			s, err := o.Claim(lobby.Player(i + 1))
			if err != nil || !b.Step(nil) || !o.Step(take) || o.lookup(s) == nil {
				t.Fatal("missing grant", i, err)
			}
		}
		stop(o)
		for range open {
			if !b.Step(nil) || !o.Step(take) {
				t.Fatal("missing retirement")
			}
		}
		if !o.sealed || !o.Settled() {
			t.Fatal("incomplete stop")
		}
		o.sealed = false
	}
}

func TestStopAllocations(t *testing.T) {
	first := stopCycle(t, 4097, 3, (*Origin).Stop)
	reuse := stopCycle(t, 4097, 3, (*Origin).Stop)
	run := reuse
	if n := testing.AllocsPerRun(1, func() { run(); run = first }); n != 0 {
		t.Fatal("first stop", n)
	}
	if n := testing.AllocsPerRun(100, reuse); n != 0 {
		t.Fatal("reused storage", n)
	}
}

func BenchmarkStop(b *testing.B) {
	const slots = 4097
	scan := func(o *Origin) {
		o.Seal()
		for i := range o.slots {
			o.Retire(o.session(uint32(i)))
		}
	}
	for _, open := range []int{1, slots} {
		for _, mode := range []string{"batch", "scan"} {
			b.Run(mode+"/open="+strconv.Itoa(open), func(b *testing.B) {
				stop := (*Origin).Stop
				if mode == "scan" {
					stop = scan
				}
				run := stopCycle(b, slots, open, stop)
				b.ReportAllocs()
				for b.Loop() {
					run()
				}
			})
		}
	}
}
