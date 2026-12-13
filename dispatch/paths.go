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
	targets []int
	words   []pathWord // Only needed when direct paths and aliases coexist.
	base    int        // Number of actions already placed by code.
}

type pathWord struct {
	mask   uint64
	before int
}

// Count the aliases before i. Subtracting that count from i gives
// the number of earlier paths that opened a slot.
func (a *pathAliases) slot(i int) int {
	if len(a.words) == 0 {
		return a.targets[i]
	}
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

	// Every action without a code has at least one distinct path. Its
	// first path in byte order opens a slot. All other paths refer back.
	names := make([]string, len(paths))
	direct := len(slots) - numeric
	extra := len(paths) - direct
	var words []pathWord
	if direct != 0 && extra != 0 {
		words = make([]pathWord, (len(paths)+63)/64)
	}
	targets := make([]int, 0, extra)
	for i, p := range paths {
		names[i] = p.path
		if words != nil && i&63 == 0 {
			words[i>>6].before = len(targets)
		}
		if slot := slots[p.action]; slot != 0 {
			targets = append(targets, slot)
			if words != nil {
				words[i>>6].mask |= uint64(1) << (i & 63)
			}
		} else {
			slots[p.action] = numeric + (i - len(targets)) + 1
		}
	}
	if extra == 0 {
		return names, nil, nil
	}
	return names, &pathAliases{targets: targets, words: words, base: numeric}, nil
}
