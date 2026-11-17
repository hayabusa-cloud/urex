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
	empty := pendingSend{}
	if empty.total() != 0 || len(empty.remaining()) != 0 || !empty.advance(1) {
		t.Fatal("zero pending send must remain complete")
	}
	p := pendingSend{buf: []byte("abc"), tail: []byte("de")}
	if p.total() != 5 || p.advance(2) || string(p.remaining()) != "c" {
		t.Fatal("first segment progress was not preserved")
	}
	if p.advance(1) || string(p.remaining()) != "de" {
		t.Fatal("first segment completion should expose the second segment")
	}
	if !p.advance(99) || p.off != 5 || len(p.remaining()) != 0 {
		t.Fatal("advance past the end should clamp to logical completion")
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
	if string(s.current.remaining()) != "ef" {
		t.Fatal("wrap overwrote the outstanding payload")
	}
	s.finishCurrent()
	if string(s.current.remaining()) != "WX" || s.current.receipt != 3 {
		t.Fatal("wrapped send lost its first segment or receipt")
	}
	if s.current.advance(2) || string(s.current.remaining()) != "YZ" {
		t.Fatal("wrapped send did not preserve segment order")
	}
	if !s.current.advance(2) {
		t.Fatal("wrapped send did not complete at its logical boundary")
	}
	s.finishCurrent()
	if s.current != nil || s.items != 0 || s.bytes != 0 || s.write != 0 {
		t.Fatal("final retirement did not return all arena capacity")
	}
	for _, p := range s.records {
		if p.buf != nil || p.tail != nil || p.handler != nil || p.receipt != 0 {
			t.Fatal("retired record retains payload or completion identity")
		}
	}
	s.enqueue([]byte("12345678"), nil, 4)
	if s.canEnqueue(1) || string(s.current.remaining()) != "12345678" {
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
			p := s.current
			if p.receipt != firstReceipt {
				t.Fatal("receipt order changed")
			}
			want := model[0]
			for p.off < p.total() {
				part := p.remaining()
				if !bytes.Equal(part, want[p.off:p.off+len(part)]) {
					t.Fatal("admission or reuse overwrote a live payload")
				}
				p.advance(1 + rng.IntN(len(part)))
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

func TestConnSendStateMetadataLimitAndDiscard(t *testing.T) {
	s := newConnSendState(2, 64)
	s.enqueue([]byte("first"), nil, 1)
	s.enqueue([]byte("second"), &EffHandler{}, 2)
	if s.canEnqueue(1) {
		t.Fatal("record limit admitted another send")
	}
	current := s.current
	s.discardQueued()
	if s.current != current || s.items != 1 || s.bytes != 5 || string(current.remaining()) != "first" {
		t.Fatal("discardQueued changed the in-flight loan")
	}
	s.discardQueued()
	s.reset()
	if s.current != nil || !s.canEnqueue(64) {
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
		s.finishCurrent()
		s.enqueue(data, nil, 3)
		s.finishCurrent()
		s.finishCurrent()
	})
	if allocs != 0 {
		t.Fatalf("send storage allocations = %g, want 0", allocs)
	}
}
