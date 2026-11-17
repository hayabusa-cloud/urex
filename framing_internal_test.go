// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "testing"

func TestAlignedBufferCapacityDoesNotClampAboveLargestTier(t *testing.T) {
	want := TierTitan.Size() + 1
	if got := alignedBufferCapacity(want); got != want {
		t.Fatalf("alignedBufferCapacity(%d) = %d, want %d", want, got, want)
	}
}
