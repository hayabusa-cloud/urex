// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import "math/bits"

// Leaf words hold consecutive actor indices. Earlier words summarize
// nonempty children. Bit p in the flat prefix names child word p+1.
type targets struct {
	words []uint64
	first int // first leaf word
}

func newTargets(n int) targets {
	leaves := (n + 63) / 64
	first := 0
	for width := 1; width < leaves; width *= 64 {
		first += width
	}
	return targets{words: make([]uint64, first+leaves), first: first}
}

func (t targets) set(i int, present bool) {
	i += t.first * 64
	for {
		j := i / 64
		mask := uint64(1) << (i % 64)
		if present {
			t.words[j] |= mask
		} else {
			t.words[j] &^= mask
		}
		// A sibling keeps the parent bit set in either direction.
		if j == 0 || t.words[j]&^mask != 0 {
			return
		}
		i = j - 1
	}
}

// All leaves are at the same depth. Visit occupied branches from low to
// high so even a retry sees the first refusal in actor declaration order.
func (v *View[R, M]) checkTargets(d Disclosure[M], node int) error {
	for m := v.target.words[node]; m != 0; m &= m - 1 {
		bit := bits.TrailingZeros64(m)
		var err error
		if node < v.target.first {
			err = v.checkTargets(d, node*64+bit+1)
		} else {
			err = v.checkRow(d, (node-v.target.first)*64+bit)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
