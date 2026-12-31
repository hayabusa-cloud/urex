// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package main

import "testing"

func Example() {
	main()
	// Output: 21
}

func TestFirstRepeat(t *testing.T) {
	for _, tc := range []struct {
		input []int
		want  int
		ok    bool
	}{
		{nil, 0, false},
		{[]int{0}, 0, false},
		{[]int{3, 4, 3}, 0, false},
		{[]int{0, 0, 1}, 0, true},
		{[]int{20, 21, 21, 22, 22}, 21, true},
	} {
		for split := 0; split <= len(tc.input); split++ {
			got, ok := firstRepeat(tc.input[:split], tc.input[split:])
			if got != tc.want || ok != tc.ok {
				t.Errorf("input %v split at %d gave (%d, %t), want (%d, %t)", tc.input, split, got, ok, tc.want, tc.ok)
			}
		}
	}
}
