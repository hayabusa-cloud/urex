// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import "testing"

func TestTargetPacking(t *testing.T) {
	for _, n := range []int{1, 64, 65, 127, 128, 4096, 4097, 4159, 4160, 262144, 262145, 1 << 20} {
		index := newTargets(n)
		words := len(index.words)
		if n+words-1 > 64*words || words > 1 && n+words-2 <= 64*(words-1) {
			t.Fatal(n, words)
		}
		// Enumerate terminal bits in tree order independently of the
		// rank calculation. Check each actor alone, including its links.
		actor := 0
		var visit func(int)
		visit = func(word int) {
			for bit := range 64 {
				if child := word*64 + bit + 1; child < words {
					visit(child)
					continue
				}
				if actor == n {
					return
				}
				index.set(actor, true)
				if index.words[word] != 1<<bit || index.words[0] == 0 {
					t.Fatal(n, actor, word, bit, index.words[word])
				}
				index.set(actor, false)
				if index.words[0] != 0 {
					t.Fatal(n, actor, "stale root")
				}
				actor++
			}
		}
		visit(0)
		if actor != n {
			t.Fatal(n, actor)
		}
	}
}
