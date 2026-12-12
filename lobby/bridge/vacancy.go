// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import "math/bits"

// Level zero marks reusable slots. Each higher level marks nonempty words
// below it. A 32-bit slot number needs at most six levels.
type vacancies [][]uint64

func newVacancies(n int) vacancies {
	var v vacancies
	for {
		words := make([]uint64, (n+63)/64)
		for i := range words {
			words[i] = ^uint64(0)
		}
		if tail := n % 64; tail != 0 {
			words[len(words)-1] = 1<<tail - 1
		}
		v = append(v, words)
		if len(words) == 1 {
			return v
		}
		n = len(words)
	}
}

func (v vacancies) take() (uint32, bool) {
	if v[len(v)-1][0] == 0 {
		return 0, false
	}
	var i uint32
	for level := len(v) - 1; level >= 0; level-- {
		i = i*64 + uint32(bits.TrailingZeros64(v[level][i]))
	}
	v.set(i, false)
	return i, true
}

func (v vacancies) set(i uint32, free bool) {
	for _, words := range v {
		mask := uint64(1) << (i % 64)
		i /= 64
		if free {
			words[i] |= mask
		} else {
			words[i] &^= mask
		}
		// Another vacancy in this word keeps the parent bit set.
		if words[i]&^mask != 0 {
			return
		}
	}
}
