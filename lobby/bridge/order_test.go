// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"math"
	"sync"
	"testing"

	"code.hybscloud.com/urex/lobby"
)

func TestTicketWidths(t *testing.T) {
	for _, tc := range []struct{ capacity, width int }{
		{2, 1}, {1 << 8, 1}, {1<<8 + 1, 2}, {1 << 16, 2}, {1<<16 + 1, 3},
		{1 << 24, 3}, {1<<24 + 1, 4}, {1 << 32, 4}, {1<<32 + 1, 5}, {2 * math.MaxUint32, 5},
	} {
		n, w := uint64(tc.capacity), ticketBytes(tc.capacity)
		if w != tc.width {
			t.Fatal(n, w)
		}
		// Back only the first two positions. Wrap the real modulus even
		// for counts that would need gigabytes of ticket storage.
		q := ticketOrder{make([]byte, 2*w), n, w}
		q.put(1, n-1)
		var wg sync.WaitGroup
		wg.Go(func() {
			for i := range uint64(128) {
				label := i * 0x01030507 % n
				if i == 0 {
					label = n - 1
				}
				q.put(i*n, label)
				if got := q.get(0); got != label {
					t.Error(n, got, label)
					return
				}
			}
		})
		for i := range uint64(128) {
			if got := q.get(i*n + 1); got != n-1 {
				t.Error("neighbor", n, got)
				break
			}
		}
		wg.Wait()
	}
}

// Park both replies. The settlement order selects the next free credit
// independently of the slot that will use it.
func parkedPair(t *testing.T, first int) (*Owner, *Origin, [2]lobby.Session) {
	t.Helper()
	b := owner(t, 1, 2, 2)
	o := b.Origin(0)
	var sessions [2]lobby.Session
	for i := range sessions {
		s, err := o.Claim(lobby.Player(i + 1))
		if err != nil || !b.Step(nil) || !o.StepReady(take) {
			t.Fatal("claim", i, err)
		}
		sessions[i] = s
	}
	for i, s := range sessions {
		if err := o.Submit(s, lobby.Request{Sequence: 1, Op: lobby.Status}); err != nil ||
			o.slots[i].pending != credit(i+1) || !b.Step(nil) || !o.StepReady(func(lobby.Decision) bool { return false }) {
			t.Fatal("park", i, err)
		}
	}
	for _, i := range []int{1 - first, first} {
		if !o.Wake(sessions[i]) || !o.StepReady(take) {
			t.Fatal("settle", i)
		}
	}
	return b, o, sessions
}

// For each assignment, realize every order of two commands and their
// retirements that respects command before retirement in each slot.
func TestTicketOrders(t *testing.T) {
	for shift := range 2 {
		for x := range 2 {
			y := 1 - x
			retireX, retireY := 2+(x+shift)%2, 2+(y+shift)%2
			for _, order := range [][4]int{
				{x, retireX, y, retireY},
				{x, y, retireX, retireY},
				{x, y, retireY, retireX},
			} {
				b, o, sessions := parkedPair(t, x)
				for _, label := range order {
					if label >= 2 {
						o.Retire(sessions[label-2])
					} else {
						s := sessions[(label+shift)%2]
						if err := o.Submit(s, lobby.Request{Sequence: 2, Op: lobby.Status}); err != nil {
							t.Fatal(err)
						}
					}
				}
				for j, label := range order {
					if got := o.order.get(o.observed); got != uint64(label) || !b.Step(nil) || !o.StepReady(take) {
						t.Fatal(shift, order, j, got)
					}
				}
				if !o.Settled() {
					t.Fatal(shift, order)
				}
			}
		}
	}
}

func TestRetirementOutlivesExchange(t *testing.T) {
	b := owner(t, 2, 2, 1)
	o := b.Origin(1)
	const player = lobby.Player(math.MaxUint64)
	want := func(s lobby.Session) func(lobby.Decision) bool {
		return func(d lobby.Decision) bool {
			if d != (lobby.Decision{Session: s, Result: lobby.OK}) {
				t.Fatal("claim", d)
			}
			return true
		}
	}
	first, err := o.Claim(player)
	if err != nil || !b.Step(nil) || !o.StepReady(want(first)) {
		t.Fatal(err)
	}
	if err := o.Submit(first, lobby.Request{Sequence: 1, Op: lobby.Fill}); err != nil {
		t.Fatal(err)
	}
	o.Retire(first)
	var seat lobby.Membership
	if !b.Step(func(x lobby.Change) { seat = x.After }) || seat.Session != first ||
		!o.StepReady(func(lobby.Decision) bool { t.Fatal("retired offer"); return false }) {
		t.Fatal("lost placement", seat)
	}
	// Only one exchange exists. Reuse it before the owner takes the
	// intervening retirement. A new claim for the same player must work.
	second, err := o.Claim(player)
	if err != nil || first.Slot == second.Slot {
		t.Fatal(first, second, err)
	}
	var removed lobby.Change
	if !b.Step(func(x lobby.Change) { removed = x }) || removed != (lobby.Change{Player: player, Before: seat}) ||
		!b.Step(nil) || !o.StepReady(take) || o.lookup(first) != nil || !o.StepReady(want(second)) {
		t.Fatal("retirement", removed)
	}
	o.Stop()
	if !b.Step(nil) || !o.StepReady(take) || !o.Settled() {
		t.Fatal("shutdown")
	}
}
