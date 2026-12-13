// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package vacancy selects the first clear leaf of a 64-way tree.
// Each bit records whether all leaves under one child are unavailable.
package vacancy

import (
	"math"
	"math/bits"
)

// Words gives the minimum word count for n positive positions. The root
// starts as one leaf. Expanding a leaf into a word adds 63 positions.
func Words(n int) int { return (n + 61) / 63 }

// Layout is the node number of the leftmost leaf. Words occupy nodes
// [0, words) in breadth-first order. In selection order the leaves run
// from the leftmost leaf through 64*words, then wrap once to words.
// With 65 positions the first 64 are under word 1 and the last is node 2.
type Layout uint32

// New computes the layout shared by masks of the given word count.
func New(words int) Layout {
	i := 0
	for i < words {
		i = 64*i + 1
	}
	return Layout(i)
}

// Leaf identifies the same position in all masks of the same word count.
type Leaf int

// Take removes the first available leaf. The caller guarantees a real
// vacancy. A zero-word tree has just the implicit leaf zero.
func Take(full []uint64) Leaf {
	node := Leaf(0)
	for int(node) < len(full) {
		node = 64*node + 1 + Leaf(bits.TrailingZeros64(^full[node]))
	}
	node.Flip(full)
	return node
}

// Rank returns the position of a real leaf in selection order.
func (l Layout) Rank(words int, node Leaf) uint32 {
	i := int(node) - int(l)
	if i < 0 {
		i += 63*words + 1
	}
	return uint32(i)
}

// At returns the leaf at rank i. Node numbers and padding positions
// can exceed the 32-bit range of real positions.
func (l Layout) At(words, i int) Leaf {
	i += int(l)
	if i > 64*words {
		i -= 63*words + 1
	}
	return Leaf(i)
}

// Flip changes one leaf's availability. A change reaches the parent
// exactly when every sibling is full.
func (node Leaf) Flip(full []uint64) {
	for node != 0 {
		node--
		bit := uint64(1) << (node & 63)
		node >>= 6
		word := &full[node]
		*word ^= bit
		if *word|bit != math.MaxUint64 {
			break
		}
	}
}
