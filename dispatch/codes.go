// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch

import "math/bits"

// Give every action with a numeric name one direct code. The remaining
// distinct codes share those actions through a dense array of targets.
type codeIndex struct {
	pages   [256]codePage
	bitmaps []codeBitmap
	aliases *codeAliases
}

type codeAliases struct {
	pairs   []codePair
	bitmaps []codeBitmap
	targets []uint16
}

type codePair struct{ direct, aliases codePage }

const (
	codeWindow = iota + 1
	codeRank
	codeSplit
)

// A page is empty, a full circular window, a bitmap, or a pair of
// disjoint pages. Only pages with aliases need a pair.
type codePage struct {
	base  uint16 // Zero-based window start, bitmap index or pair index.
	kind  byte
	first byte
	shift byte
	last  byte
}

type codeMask [4]uint64

type codeBitmap struct {
	mask  codeMask
	start [4]uint16 // Zero-based position of each word's first set bit.
}

// Rotate the residue above the quotient. A low byte off the stride
// then lands beyond even a full window.
func (p codePage) window(lo byte) int {
	i := bits.RotateLeft8(lo-p.first, -int(p.shift))
	if i > p.last {
		return -1
	}
	return int(p.base) + int(i)
}

func (b *codeBitmap) rank(lo byte) int {
	word := b.mask[lo>>6]
	bit := uint64(1) << (lo & 63)
	if word&bit == 0 {
		return -1
	}
	return int(b.start[lo>>6]) + bits.OnesCount64(word&(bit-1))
}

// position returns a dense zero-based position, or -1 for a miss.
func (p codePage) position(bitmaps []codeBitmap, lo byte) int {
	switch p.kind {
	case codeWindow:
		return p.window(lo)
	case codeRank:
		return bitmaps[p.base].rank(lo)
	}
	return -1
}

// Cut the circle at its largest gap and use the largest power of two
// dividing every step. Only a full window gives a dense index.
func (m codeMask) page(base int) (codePage, int) {
	last := len(m) - 1
	for last >= 0 && m[last] == 0 {
		last--
	}
	if last < 0 {
		return codePage{}, 0
	}
	prev := 64*last + bits.Len64(m[last]) - 1 - 256
	var first, steps byte
	count, gap := 0, 0
	for j, word := range m {
		for ; word != 0; word &= word - 1 {
			count++
			x := 64*j + bits.TrailingZeros64(word)
			step := x - prev
			steps |= byte(step) // A singleton's only step is 256.
			if step > gap {
				gap, first = step, byte(x)
			}
			prev = x
		}
	}
	shift := bits.TrailingZeros8(steps)
	span := (256 - gap) >> shift
	if span+1 == count {
		return codePage{uint16(base), codeWindow, first, byte(shift), byte(span)}, count
	}
	return codePage{base: uint16(base), kind: codeRank}, count
}

type codeSet [256]codeMask

func (s *codeSet) add(code uint16) {
	s[code>>8][byte(code)>>6] |= uint64(1) << (code & 63)
}

// Each nonempty page follows at most 255 pages of 256 entries.
// A word starts at most 192 positions into its page. Plan the
// intervals first so each sparse page takes exactly one bitmap.
func (s *codeSet) pack(pages *[256]codePage) (bitmaps []codeBitmap, size, used int) {
	n := 0
	for hi, mask := range s {
		p, count := mask.page(size)
		pages[hi] = p
		size += count
		if p.kind == codeRank {
			n++
		}
		if count != 0 {
			used++
		}
	}
	if n == 0 {
		return
	}
	bitmaps = make([]codeBitmap, n)
	next := 0
	for hi := range pages {
		p := &pages[hi]
		if p.kind != codeRank {
			continue
		}
		b := codeBitmap{mask: s[hi]}
		start := int(p.base)
		for i, word := range b.mask {
			b.start[i] = uint16(start)
			start += bits.OnesCount64(word)
		}
		p.base = uint16(next)
		bitmaps[next] = b
		next++
	}
	return
}

// Leave a zero slot for each action still awaiting its first path.
func (v *vocabulary[C, B, R]) indexCodes(slots []int) (*codeIndex, int, error) {
	var set codeSet
	var numeric int
	hasAliases := false
	for i, d := range v.actions {
		first := -1
		for _, n := range d.names {
			if n.kind != codeKind || int(n.code) == first {
				continue
			}
			if first < 0 {
				first = int(n.code)
			} else {
				hasAliases = true
				first = min(first, int(n.code))
			}
		}
		if first >= 0 {
			set.add(uint16(first))
			numeric++
		}
		slots[i] = first
	}

	// Give the least code of each action a direct slot. A short count
	// means two declarations chose the same code.
	c := new(codeIndex)
	var count int
	c.bitmaps, count, _ = set.pack(&c.pages)
	if count != numeric {
		return nil, 0, ErrRoutes
	}
	for i, first := range slots {
		if first < 0 {
			slots[i] = 0
		} else {
			slots[i] = c.pages[first>>8].position(c.bitmaps, byte(first)) + 1
		}
	}
	if hasAliases {
		clear(set[:])
		if err := v.indexAliases(c, &set, slots); err != nil {
			return nil, 0, err
		}
	}
	return c, count, nil
}

// An alias must miss every direct code. A direct hit is legal only
// for the declaration that owns the slot.
func (v *vocabulary[C, B, R]) indexAliases(c *codeIndex, set *codeSet, slots []int) error {
	for i, d := range v.actions {
		for _, n := range d.names {
			if n.kind != codeKind {
				continue
			}
			k := c.pages[n.code>>8].position(c.bitmaps, byte(n.code))
			if k < 0 {
				set.add(n.code)
			} else if k+1 != slots[i] {
				return ErrRoutes
			}
		}
	}

	// At least one alias leaves at most 65,535 numeric actions, even
	// when the path-only suffix takes the total beyond the code space.
	var pages [256]codePage
	bitmaps, count, used := set.pack(&pages)
	a := &codeAliases{
		pairs:   make([]codePair, used),
		bitmaps: bitmaps,
		targets: make([]uint16, count),
	}
	for i, d := range v.actions {
		for _, n := range d.names {
			if n.kind != codeKind {
				continue
			}
			j := pages[n.code>>8].position(bitmaps, byte(n.code))
			if j < 0 {
				continue
			}
			target := uint16(slots[i])
			if old := a.targets[j]; old != 0 && old != target {
				return ErrRoutes
			}
			a.targets[j] = target
		}
	}
	next := 0
	for hi := range pages {
		if p := pages[hi]; p.kind != 0 {
			a.pairs[next] = codePair{c.pages[hi], p}
			c.pages[hi] = codePage{base: uint16(next), kind: codeSplit}
			next++
		}
	}
	c.aliases = a
	return nil
}
