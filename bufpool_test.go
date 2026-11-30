// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"

	"code.hybscloud.com/urex"
)

func TestAlignBufferSize(t *testing.T) {
	tests := []struct {
		in   int
		want int
	}{
		{1, 32},        // rounds up to pico
		{100, 128},     // rounds up to nano
		{1000, 2048},   // rounds up to small
		{4096, 8192},   // rounds up to medium
		{8192, 8192},   // exact medium
		{10000, 32768}, // rounds up to big
	}
	for _, tt := range tests {
		got := urex.AlignBufferSize(tt.in)
		if got != tt.want {
			t.Errorf("AlignBufferSize(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

func TestTierByBufSize(t *testing.T) {
	tests := []struct {
		size int
		want urex.ReadBufferTier
	}{
		{1, urex.TierPico},
		{33, urex.TierNano},
		{129, urex.TierMicro},
		{2048, urex.TierSmall},
		{8192, urex.TierMedium},
		{32768, urex.TierBig},
		{131072, urex.TierLarge},
		{524288, urex.TierGreat},
		{2097152, urex.TierHuge},
		{8388608, urex.TierVast},
		{33554432, urex.TierGiant},
		{33554433, urex.TierTitan},
	}
	for _, tt := range tests {
		got := urex.TierByBufSize(tt.size)
		if got != tt.want {
			t.Errorf("TierByBufSize(%d) = %v, want %v", tt.size, got, tt.want)
		}
	}
}

func TestNewReadPool(t *testing.T) {
	rp := urex.NewReadPool(16, urex.TierMedium)
	if rp.Size() != 8192 {
		t.Errorf("ReadPool.Size() = %d, want 8192", rp.Size())
	}
}

func TestReadPoolBufferTiers(t *testing.T) {
	tests := []struct {
		name string
		tier urex.ReadBufferTier
		size int
	}{
		{name: "pico", tier: urex.TierPico, size: 32},
		{name: "nano", tier: urex.TierNano, size: 128},
		{name: "micro", tier: urex.TierMicro, size: 512},
		{name: "small", tier: urex.TierSmall, size: 2048},
		{name: "medium", tier: urex.TierMedium, size: 8192},
		{name: "big", tier: urex.TierBig, size: 32768},
		{name: "large", tier: urex.TierLarge, size: 131072},
		{name: "great", tier: urex.TierGreat, size: 524288},
		{name: "invalid", tier: urex.ReadBufferTier(-1), size: 8192},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rp := urex.NewReadPool(1, tt.tier)
			if got := rp.Size(); got != tt.size {
				t.Fatalf("ReadPool.Size() = %d, want %d", got, tt.size)
			}
			conn := urex.Conn(100)
			if idx := rp.Acquire(conn); idx < 0 {
				t.Fatal("Acquire returned -1")
			}
			if got := len(rp.Buffer(conn)); got != tt.size {
				t.Fatalf("Buffer length = %d, want %d", got, tt.size)
			}
		})
	}
}

func TestReadPoolUsesDistinctSlots(t *testing.T) {
	rp := urex.NewReadPool(2, urex.TierPico)
	first := urex.Conn(1)
	second := urex.Conn(2)

	firstIndex := rp.Acquire(first)
	secondIndex := rp.Acquire(second)
	if firstIndex < 0 || secondIndex < 0 {
		t.Fatal("both Acquires should succeed")
	}
	if firstIndex == secondIndex {
		t.Fatalf("pooled indexes alias: %d", firstIndex)
	}

	firstBuf := rp.Buffer(first)
	secondBuf := rp.Buffer(second)
	firstBuf[0] = 1
	if secondBuf[0] != 0 {
		t.Fatal("pooled buffers share backing storage")
	}
}

func TestReadPoolAcquireRelease(t *testing.T) {
	rp := urex.NewReadPool(4, urex.TierSmall)
	if rp.Size() != 2048 {
		t.Fatalf("ReadPool.Size() = %d, want 2048", rp.Size())
	}

	conn := urex.Conn(10)
	idx := rp.Acquire(conn)
	if idx < 0 {
		t.Fatal("Acquire returned -1, expected valid index")
	}

	// Re-acquire the same conn returns the same index.
	idx2 := rp.Acquire(conn)
	if idx2 != idx {
		t.Errorf("re-Acquire = %d, want %d", idx2, idx)
	}

	rp.Release(conn)

	// After release, re-acquire gets a new index (may differ).
	idx3 := rp.Acquire(conn)
	if idx3 < 0 {
		t.Fatal("Acquire after Release returned -1")
	}
	rp.Release(conn)
}

func TestReadPoolExhaustion(t *testing.T) {
	// A request for three slots provisions four usable buffers.
	rp := urex.NewReadPool(3, urex.TierPico)
	for conn := urex.Conn(1); conn <= 4; conn++ {
		if idx := rp.Acquire(conn); idx < 0 {
			t.Fatalf("Acquire(%d) = %d", conn, idx)
		}
		if buf := rp.Buffer(conn); len(buf) != rp.Size() || cap(buf) != rp.Size() {
			t.Fatalf("Buffer(%d) length %d, capacity %d, want %d", conn, len(buf), cap(buf), rp.Size())
		}
	}

	if got := rp.Acquire(5); got != -1 || rp.Buffer(5) != nil {
		t.Fatalf("exhausted Acquire(5) = %d, buffer present = %v", got, rp.Buffer(5) != nil)
	}
	slot := rp.Acquire(2)
	rp.Release(2)
	if got := rp.Acquire(5); got < 0 || got != slot {
		t.Fatalf("Acquire(5) = %d, want returned slot %d", got, slot)
	}
}

func TestReadPoolBuffer(t *testing.T) {
	rp := urex.NewReadPool(1, urex.TierMedium)
	conn := urex.Conn(7)

	if rp.Buffer(conn) != nil {
		t.Fatal("Buffer without Acquire should return nil")
	}

	idx := rp.Acquire(conn)
	if idx < 0 {
		t.Fatal("Acquire returned -1")
	}

	buf := rp.Buffer(conn)
	if len(buf) != rp.Size() {
		t.Fatalf("Buffer length = %d, want %d", len(buf), rp.Size())
	}

	buf[0] = 0x7F
	if got := rp.Buffer(conn)[0]; got != 0x7F {
		t.Fatalf("Buffer should expose the acquired slot, got 0x%X", got)
	}

	rp.Release(conn)
	if rp.Buffer(conn) != nil {
		t.Fatal("Buffer after Release should return nil")
	}
}
