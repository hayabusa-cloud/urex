// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"math"

	"code.hybscloud.com/urex/lobby/internal/vacancy"
)

// A slot awaiting acknowledgment or the end of a retired offer belongs
// to neither set. Each half of masks records the absence of one set.
type slotIndex struct {
	masks  []uint64
	layout vacancy.Layout
}

func (v slotIndex) free() []uint64 {
	n := len(v.masks) / 2
	return v.masks[:n:n]
}

func (v slotIndex) open() []uint64 { return v.masks[len(v.masks)/2:] }

func initSlotIndexes(origins []Origin, slots int) {
	// Either search can be empty, even with just one slot. Keep a root
	// word and block every padding position in both masks.
	words := max(1, vacancy.Words(slots))
	layout := vacancy.New(words)
	width := 2 * words
	masks := make([]uint64, len(origins)*width)
	first := slotIndex{masks[:width:width], layout}
	for i := slots; i < 63*words+1; i++ {
		layout.At(words, i).Flip(first.free())
	}
	open := first.open()
	for i := range open {
		open[i] = math.MaxUint64
	}
	origins[0].index = first
	for i := 1; i < len(origins); i++ {
		masks = masks[width:]
		copy(masks, first.masks)
		origins[i].index = slotIndex{masks[:width:width], layout}
	}
}

// A claim moves the same leaf between masks, even across the rank wrap.
func (v slotIndex) claim() (uint32, bool) {
	free := v.free()
	if free[0] == math.MaxUint64 {
		return 0, false
	}
	node := vacancy.Take(free)
	node.Flip(v.open())
	return v.layout.Rank(len(free), node), true
}

func (v slotIndex) withdraw() (uint32, bool) {
	open := v.open()
	if len(open) == 0 || open[0] == math.MaxUint64 {
		return 0, false
	}
	return v.layout.Rank(len(open), vacancy.Take(open)), true
}

// release restores reuse once the last borrow or acknowledgment settles.
func (v slotIndex) release(i uint32) {
	n := len(v.masks) / 2
	v.layout.At(n, int(i)).Flip(v.masks[:n])
}

// close removes a known open slot without choosing the next one.
func (v slotIndex) close(i uint32) {
	n := len(v.masks) / 2
	v.layout.At(n, int(i)).Flip(v.masks[n:])
}
