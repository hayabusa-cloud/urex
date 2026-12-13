// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import "math/bits"

// Bit i reports whether word i+1 is nonempty if that word exists.
// All remaining bits name actors, even in a word that also has links.
type targets struct {
	words []uint64
	first int // bit of the first actor in declaration order
}

func newTargets(n int) targets {
	// W words spend W-1 bits on links, leaving 63W+1 for actors.
	count := max(1, (n+61)/63)
	// Depth-first traversal visits the deepest bits first, then wraps
	// once to the actors just after the links on the preceding level.
	first := 0
	for first < count-1 {
		first = (first + 1) * 64
	}
	return targets{words: make([]uint64, count), first: first}
}

func (t targets) slots() int { return 63*len(t.words) + 1 }

func (t targets) set(i int, present bool) {
	i += t.first
	if i >= 64*len(t.words) {
		i -= t.slots()
	}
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

// Check in declaration order up to the first refusal on every attempt.
func (v *View[R, M]) checkTargets(d Disclosure[M], node int) error {
	for m := v.target.words[node]; m != 0; m &= m - 1 {
		i := node*64 + bits.TrailingZeros64(m)
		var err error
		if i < len(v.target.words)-1 {
			err = v.checkTargets(d, i+1)
		} else {
			i -= v.target.first
			if i < 0 {
				i += v.target.slots()
			}
			err = v.checkRow(d, i)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
