// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex

import (
	"testing"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

// Two keys start at the final slot. The intervening key starts at zero
// and cannot move into the hole at the final slot.
func TestBoundedRouteDeletionAcrossWrap(t *testing.T) {
	table := newBoundedTokenRouteTable[runtimeCompletionRoute](3)
	last := len(table.fixed) - 1
	var first, middle, final takt.Token
	for tok := takt.Token(1); first == 0 || middle == 0 || final == 0; tok++ {
		switch table.fixedIndex(tok) {
		case last:
			if first == 0 {
				first = tok
			} else if final == 0 {
				final = tok
			}
		case 0:
			middle = tok
		}
	}
	target := runtimeCompletionRoute{kind: runtimeRouteSend, fd: 7}
	sibling := runtimeCompletionRoute{kind: runtimeRouteRecv, fd: 8}
	control := runtimeCompletionRoute{kind: runtimeRouteCancel, fd: 7, cancelPeer: first}
	table.Store(first, target)
	table.Store(middle, sibling)
	table.Store(final, control)
	table.Delete(first)
	if _, ok := table.Load(first); ok {
		t.Fatal("completed target remained live")
	}
	if got, ok := table.Load(final); !ok || got != control {
		t.Fatal("remaining cancel is unreachable from its home")
	}
	if got, ok := table.Load(middle); !ok || got != sibling {
		t.Fatal("another connection lost its receive")
	}
	var calls, controls, siblings int
	table.ForEach(func(tok takt.Token, value runtimeCompletionRoute) bool {
		calls++
		switch {
		case tok == final && value == control:
			controls++
		case tok == middle && value == sibling:
			siblings++
		default:
			t.Fatalf("unexpected surviving route %v", tok)
		}
		return true
	})
	if calls != table.Len() || controls != 1 || siblings != 1 {
		t.Fatalf("scan returned %d controls and %d siblings in %d calls", controls, siblings, calls)
	}
	calls = 0
	table.ForEach(func(takt.Token, runtimeCompletionRoute) bool {
		calls++
		return false
	})
	if calls != 1 {
		t.Fatalf("visitor stopped after %d calls", calls)
	}
	table.Delete(final)
	table.Delete(middle)
	if table.Len() != 0 {
		t.Fatal("completed tokens remain in the table")
	}
}

// Two framed residents can own two targets per connection and one listener
// target. All five targets can still have a cancellation in the same table.
func TestFramedRouteCapacityAtConstruction(t *testing.T) {
	const residents = 2
	f, err := NewFramed(FramedOptions{Residents: residents, Blocks: 1, Records: 1})
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(PolicyOptions[int]{Residents: residents, Inbound: residents,
		Reservations: 2 * residents, ControlReservations: residents,
		Budget:         Resources{Bytes: 8192 * residents, Blocks: residents, Requests: 4 * residents},
		ControlReserve: Resources{Requests: 2 * residents}})
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultRuntimeOptions()
	opts.Policy, opts.Framed = p, f
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18 }}
	r, err := NewRuntime(nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	const targets = 2*residents + 1
	slots := len(r.routes.fixed)
	if slots < 2*(2*targets) || slots&(slots-1) != 0 || r.routes.Len() != 0 {
		t.Fatalf("%d live routes in %d slots for %d targets and their cancellations", r.routes.Len(), slots, targets)
	}
}
