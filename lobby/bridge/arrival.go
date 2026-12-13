// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"math/bits"
	"sync/atomic"

	"code.hybscloud.com/urex/lobby"
)

// All words signal the same owner. Store the channel once per word so
// each origin needs only one pointer for selection and notification.
type arrivalWord struct {
	marks  atomic.Uint64
	notify chan<- struct{}
}

// A lone origin needs no selection bit.
const directOrigin = 64

// Keep the bit set through service. Publishers of an already marked origin
// need only a load. A late mark may cost a probe but never grants a ticket.
func (o *Origin) announce() {
	if o.shift != directOrigin {
		bit := uint64(1) << o.shift
		if o.word.marks.Load()&bit == 0 {
			o.word.marks.Or(bit)
		}
	}
}

// Only the owner clears a mark, and only after seeing the FIFO empty.
// A publisher that saw the old bit stored its position before this clear.
// A later publisher will set the bit itself.
func (o *Origin) recheck(n uint64) bool {
	bit := uint64(1) << o.shift
	o.word.marks.And(^bit)
	if n == o.published.Load() {
		return false
	}
	o.word.marks.Or(bit)
	return true
}

// Scan [lo, hi) once. A concurrent arrival behind the cursor leaves its
// mark and wake for the next turn. An idle pass preserves the cursor.
func (b *Owner) serve(lo, hi int, change func(lobby.Change)) bool {
	for lo < hi {
		base := lo &^ 63
		mask := b.arrivals[lo/64].marks.Load() & (^uint64(0) << (lo & 63))
		for ; mask != 0; mask &= mask - 1 {
			i := base + bits.TrailingZeros64(mask)
			if i >= hi {
				return false
			}
			o := &b.origins[i]
			n := o.answered.Load()
			if n == o.published.Load() && !o.recheck(n) {
				continue
			}
			b.next = i + 1
			if b.next == len(b.origins) {
				b.next = 0
			}
			b.answer(o, n, change)
			return true
		}
		lo = base + 64
	}
	return false
}
