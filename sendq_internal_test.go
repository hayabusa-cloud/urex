// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

// Synthetic fixtures enter after connection admission; provision the same
// bounded send storage without replacing any deliberately supplied state.
func withTestSendStorage(rt *Runtime) *Runtime {
	for conn, buf := range rt.connBufs {
		if rt.sends[conn] == nil {
			rt.openConn(conn)
			rt.connBufs[conn] = buf
		}
	}
	return rt
}

func testSendState(payloads ...string) *connSendState {
	s := newConnSendState(DefaultMaxPendingSends, DefaultMaxPendingSendBytes)
	for _, data := range payloads {
		s.enqueue([]byte(data), nil, 0)
	}
	return s
}

func TestPendingSendTotalAndZeroLength(t *testing.T) {
	s := newConnSendState(2, 6)
	s.enqueue(nil, nil, 0)
	if len(s.remaining()) != 0 || !s.advance(1) || s.finishCurrent().size != 0 {
		t.Fatal("zero pending send must remain complete")
	}
	s.enqueue([]byte("ab"), nil, 1)
	s.enqueue([]byte("c"), nil, 2)
	s.finishCurrent()
	s.enqueue([]byte("abcde"), nil, 3)
	s.finishCurrent()
	if s.advance(2) || string(s.remaining()) != "c" {
		t.Fatal("first segment progress was not preserved")
	}
	if s.advance(1) || string(s.remaining()) != "de" {
		t.Fatal("first segment completion should expose the second segment")
	}
	if !s.advance(99) || s.off != 5 || len(s.remaining()) != 0 || s.finishCurrent().size != 5 {
		t.Fatal("advance past the end should clamp to logical completion")
	}
}

func TestConnSendStateOperands(t *testing.T) {
	for capacity := 1; capacity <= 17; capacity++ {
		data := make([]byte, capacity)
		for i := range data {
			data[i] = byte(i + 1)
		}
		s := newConnSendState(1, capacity)
		for start := range capacity {
			for size := 1; size <= capacity; size++ {
				// Seed an empty interval at every possible position, including
				// positions that the empty-queue reset normally canonicalizes.
				s.read = start
				s.enqueue(data[:size], nil, 1)
				for off := range size {
					part := s.remaining()
					pos := (start + off) % capacity
					n := min(size-off, capacity-pos)
					if len(part) != n || cap(part) != n || &part[0] != &s.arena[pos] || !bytes.Equal(part, data[off:off+n]) {
						t.Fatalf("capacity=%d start=%d size=%d offset=%d operand=%v cap=%d", capacity, start, size, off, part, cap(part))
					}
					if s.advance(1) != (off+1 == size) || s.bytes != size || s.read != start {
						t.Fatalf("premature release or completion at capacity=%d start=%d size=%d offset=%d", capacity, start, size, off)
					}
				}
				if done := s.finishCurrent(); done.size != size || done.receipt != 1 || s.off != 0 || s.bytes != 0 {
					t.Fatalf("retired %+v, offset=%d bytes=%d", done, s.off, s.bytes)
				}
			}
		}
	}
}

func TestConnSendStateWrapAndRetirement(t *testing.T) {
	s := newConnSendState(3, 8)
	s.enqueue([]byte("abcd"), nil, 1)
	s.enqueue([]byte("ef"), nil, 2)
	if s.canEnqueue(3) {
		t.Fatal("byte limit admitted an oversized payload")
	}
	s.finishCurrent()
	s.enqueue([]byte("WXYZ"), nil, 3)
	if string(s.remaining()) != "ef" {
		t.Fatal("wrap overwrote the outstanding payload")
	}
	s.finishCurrent()
	if string(s.remaining()) != "WX" || s.records[s.head].receipt != 3 {
		t.Fatal("wrapped send lost its first segment or receipt")
	}
	if s.advance(2) || string(s.remaining()) != "YZ" {
		t.Fatal("wrapped send did not preserve segment order")
	}
	if !s.advance(2) {
		t.Fatal("wrapped send did not complete at its logical boundary")
	}
	s.finishCurrent()
	if s.items != 0 || s.bytes != 0 || s.head != 0 || s.read != 0 || s.off != 0 {
		t.Fatal("final retirement did not return all arena capacity")
	}
	for _, p := range s.records {
		if p != (pendingSend{}) {
			t.Fatal("retired record retains payload or completion identity")
		}
	}
	s.enqueue([]byte("12345678"), nil, 4)
	if s.canEnqueue(1) || string(s.remaining()) != "12345678" {
		t.Fatal("full arena capacity was not reusable")
	}
}

func TestConnSendStateMatchesFIFO(t *testing.T) {
	s := newConnSendState(7, 31)
	rng := rand.New(rand.NewPCG(19, 41))
	var model [][]byte
	nextReceipt := sendReceipt(1)
	firstReceipt := sendReceipt(1)
	for range 10000 {
		size := 1 + rng.IntN(20)
		if rng.IntN(2) == 0 && s.canEnqueue(size) {
			data := bytes.Repeat([]byte{byte(nextReceipt)}, size)
			s.enqueue(data, nil, nextReceipt)
			model = append(model, data)
			nextReceipt++
		} else if len(model) > 0 {
			if s.records[s.head].receipt != firstReceipt {
				t.Fatal("receipt order changed")
			}
			want := model[0]
			for s.off < len(want) {
				part := s.remaining()
				if !bytes.Equal(part, want[s.off:s.off+len(part)]) {
					t.Fatal("admission or reuse overwrote a live payload")
				}
				s.advance(1 + rng.IntN(len(part)))
			}
			s.finishCurrent()
			model = model[1:]
			firstReceipt++
		}
		count := 0
		for _, data := range model {
			count += len(data)
		}
		if s.items != len(model) || s.bytes != count {
			t.Fatal("FIFO accounting diverged from the accepted sends")
		}
	}
}

func TestConnSendStateWrappedDiscard(t *testing.T) {
	s := newConnSendState(3, 8)
	s.enqueue([]byte("abc"), nil, 1)
	s.enqueue([]byte("defg"), nil, 2)
	s.finishCurrent()
	s.enqueue([]byte("HIJ"), nil, 3)
	s.finishCurrent()

	// The last record spans the arena boundary. Both queued successors
	// wrap to the front of the record ring and fill the byte ring.
	head := &s.records[s.head]
	s.enqueue([]byte("kl"), nil, 4)
	s.enqueue([]byte("mno"), nil, 5)
	if s.canEnqueue(1) || string(s.remaining()) != "H" || s.advance(1) {
		t.Fatal("expected a full queue with a split head")
	}
	s.discardQueued()
	if &s.records[s.head] != head || head.receipt != 3 || string(s.remaining()) != "IJ" {
		t.Fatal("discard disturbed the partially written head")
	}
	if !s.canEnqueue(5) || s.canEnqueue(6) {
		t.Fatal("partial progress released bytes before completion")
	}
	for _, p := range s.records[:2] {
		if p != (pendingSend{}) {
			t.Fatal("discard retained a wrapped successor")
		}
	}
	s.enqueue([]byte("12345"), nil, 6)
	if string(s.remaining()) != "IJ" || !s.advance(2) {
		t.Fatal("refilling the suffix overwrote the head")
	}
	s.finishCurrent()
	if s.records[s.head].receipt != 6 || string(s.remaining()) != "12345" {
		t.Fatal("new suffix was not next in FIFO order")
	}
}

func TestConnSendStateMetadataLimitAndDiscard(t *testing.T) {
	s := newConnSendState(2, 64)
	s.enqueue([]byte("first"), nil, 1)
	s.enqueue([]byte("second"), &EffHandler{}, 2)
	if s.canEnqueue(1) {
		t.Fatal("record limit admitted another send")
	}
	current := &s.records[s.head]
	s.discardQueued()
	if &s.records[s.head] != current || s.items != 1 || s.bytes != 5 || string(s.remaining()) != "first" {
		t.Fatal("discardQueued changed the in-flight loan")
	}
	s.discardQueued()
	s.reset()
	if s.items != 0 || s.off != 0 || !s.canEnqueue(64) {
		t.Fatal("reset did not return capacity")
	}
	s.discardQueued()
}

func TestConnSendStateDoesNotAllocateAfterAdmission(t *testing.T) {
	s := newConnSendState(3, 64)
	data := []byte("payload")
	allocs := testing.AllocsPerRun(1000, func() {
		s.enqueue(data, nil, 1)
		s.enqueue(data, nil, 2)
		s.advance(1)
		s.advance(len(s.remaining()))
		s.finishCurrent()
		s.enqueue(data, nil, 3)
		s.finishCurrent()
		s.finishCurrent()
	})
	if allocs != 0 {
		t.Fatalf("send storage allocations = %g, want 0", allocs)
	}
}
