// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed

import (
	"slices"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
)

// Arbiter shares output capacity among senders on one owner. Its zero value
// visits slots in index order. Keep a sender in a stable slot while it
// participates. Empty slots may be nil. Extending the roster adds slots at
// the back. Serialize calls and roster changes. Do not copy an Arbiter after use.
type Arbiter struct {
	next        []int // Links between slot indices in service order, ending at -1.
	first, last int
}

// Grow reserves room for at least slots indices. Call it during setup to
// avoid allocation in Step when the roster grows.
func (a *Arbiter) Grow(slots int) {
	if slots > cap(a.next) {
		a.next = slices.Grow(a.next, slots-len(a.next))
	}
}

func (a *Arbiter) resize(slots int) {
	old := len(a.next)
	if slots > old {
		a.Grow(slots)
		a.next = a.next[:slots]
		for i := old; i < slots-1; i++ {
			a.next[i] = i + 1
		}
		if old == 0 {
			a.first = 0
		} else {
			a.next[a.last] = old
		}
		a.last = slots - 1
		a.next[a.last] = -1
	} else if slots < old {
		// Retain surviving slots in their current service order.
		link := &a.first
		a.last = -1
		for i := a.first; i >= 0; i = a.next[i] {
			if i < slots {
				*link = i
				link = &a.next[i]
				a.last = i
			}
		}
		*link = -1
		a.next = a.next[:slots]
	}
}

// Step visits each slot at most once. An accepted frame returns its slot and
// transfers its receipt to the caller. Only the winning slot moves to the
// back. Skipped senders keep their priority when capacity returns.
// A sender error returns its slot and a zero receipt. Handle it before retrying.
//
// With only internal progress, Step returns slot -1, a zero receipt and nil.
// An entirely idle sweep returns slot -1, a zero receipt and iox.ErrWouldBlock.
func (a *Arbiter) Step(senders []*Sender) (int, urex.Receipt, error) {
	a.resize(len(senders))
	result := iox.ErrWouldBlock
	link := &a.first
	for range senders {
		slot := *link
		if s := senders[slot]; s != nil {
			receipt, err := s.Step()
			switch {
			case receipt != (urex.Receipt{}):
				if slot != a.last {
					*link = a.next[slot]
					a.next[a.last] = slot
					a.next[slot] = -1
					a.last = slot
				}
				return slot, receipt, err
			case err == nil:
				result = nil
			case err != iox.ErrWouldBlock:
				return slot, receipt, err
			}
		}
		link = &a.next[slot]
	}
	return -1, urex.Receipt{}, result
}
