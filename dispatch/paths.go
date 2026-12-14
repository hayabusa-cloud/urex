// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch

import (
	"math/bits"
	"slices"
	"strings"
)

// A literal records its declaration until the builder places the action.
type literal struct {
	path   string
	action int
}

type pathAliases struct {
	targets []int      // Slot offsets for an interval, absolute alias slots with ranks.
	words   []pathWord // Nil for a contiguous interval of slots.
	base    int        // First stored path position, or numeric slot count with ranks.
}

type pathWord struct {
	mask   uint64
	before int
}

func (a *pathAliases) slot(i int) int {
	if a.words == nil {
		// Each exterior run shares the offset at its nearest endpoint.
		return i + a.targets[min(max(i-a.base, 0), len(a.targets)-1)]
	}
	// Subtract earlier aliases to get the number of earlier openings.
	w := a.words[i>>6]
	bit := uint64(1) << (i & 63)
	prior := w.before + bits.OnesCount64(w.mask&(bit-1))
	if w.mask&bit != 0 {
		return a.targets[prior]
	}
	return a.base + (i - prior) + 1
}

func indexPaths(paths []literal, slots []int, numeric int) ([]string, *pathAliases, error) {
	slices.SortFunc(paths, func(a, b literal) int { return strings.Compare(a.path, b.path) })
	// A change of declaration within an equal-path run survives compaction.
	paths = slices.Compact(paths)
	for i := 1; i < len(paths); i++ {
		if paths[i-1].path == paths[i].path {
			return nil, nil, ErrRoutes
		}
	}

	// Each action without a code needs one distinct path. If the extra
	// paths come first and match the last numeric slots in order, every
	// remaining path must open a slot. The whole list is then a suffix.
	names := make([]string, len(paths))
	direct := len(slots) - numeric
	extra := len(paths) - direct
	if extra <= numeric && matchSlots(paths[:extra], slots, numeric-extra) {
		for i, p := range paths {
			names[i] = p.path
			slots[p.action] = numeric - extra + i + 1
		}
		return names, nil, nil
	}

	// Each group of 64 paths needs two words for ranks. When every
	// path is an alias, even the full interval fits in extra slots.
	first, last := placePaths(paths, names, slots, numeric)
	n := (len(paths) + 63) / 64
	if last-first+1 <= extra+2*n {
		targets := make([]int, last-first+1)
		for i, p := range paths[first : last+1] {
			targets[i] = slots[p.action] - (first + i)
		}
		return names, &pathAliases{targets: targets, base: first}, nil
	}

	words := make([]pathWord, n)
	targets := make([]int, 0, extra)
	for i, p := range paths {
		if i&63 == 0 {
			words[i>>6].before = len(targets)
		}
		// Only a first occurrence took the next slot during placement.
		if slot := slots[p.action]; slot <= numeric+(i-len(targets)) {
			targets = append(targets, slot)
			words[i>>6].mask |= uint64(1) << (i & 63)
		}
	}
	return names, &pathAliases{targets: targets, words: words, base: numeric}, nil
}

// Place uncoded actions in first-path order. Each step other than +1
// needs both endpoints in the stored interval. One slot suffices if
// every step is +1 but the paths do not reach the final action.
func placePaths(paths []literal, names []string, slots []int, numeric int) (first, last int) {
	next := numeric + 1
	var prev int
	for i, p := range paths {
		names[i] = p.path
		if slots[p.action] == 0 {
			slots[p.action] = next
			next++
		}
		slot := slots[p.action]
		if i > 0 && slot != prev+1 {
			if last == 0 {
				first = i - 1
			}
			last = i
		}
		prev = slot
	}
	return first, last
}

func matchSlots(paths []literal, slots []int, base int) bool {
	for i, p := range paths {
		if slots[p.action] != base+i+1 {
			return false
		}
	}
	return true
}
