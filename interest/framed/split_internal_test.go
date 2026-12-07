// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed

import (
	"math"
	"testing"

	"code.hybscloud.com/urex/interest"
)

// Exercise wire-length arithmetic independently of a multi-gigabyte backing slice.
func TestSplitWireLength(t *testing.T) {
	total := uint32(math.MaxUint32)
	if uint64(math.MaxInt) <= uint64(total) {
		return
	}
	start := total - (MaxMessageSize - HeaderSize) - 1
	end, err := nextOffset(int(total), start, MaxMessageSize)
	if err != nil || end != total-1 {
		t.Fatalf("penultimate fragment ends at %d, %v", end, err)
	}
	if end, err = nextOffset(int(total), end, MaxMessageSize); err != nil || end != total {
		t.Fatalf("last fragment ends at %d, %v", end, err)
	}
	if _, err = nextOffset(int(total)+1, 0, MaxMessageSize); err != interest.ErrLimit {
		t.Fatalf("unrepresentable total returned %v", err)
	}
}
