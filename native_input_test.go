// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"bytes"
	"context"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func TestNativeSingleBlockReceiveRetry(t *testing.T) {
	f, _, e := nativeState(t)
	c := &f.conns[e.slot]
	b := &c.inputs[0]
	last := ^uint64(0)
	b.generation = last - 1
	buf, err := f.inputBuffer(c)
	if err != nil || len(buf) != len(b.data) || b.generation != last {
		t.Fatalf("initial preparation: generation=%d length=%d error=%v", b.generation, len(buf), err)
	}
	checkRetry := func() {
		t.Helper()
		again, err := f.inputBuffer(c)
		if err != nil || len(again) != len(buf) || &again[0] != &buf[0] || b.generation != last {
			t.Fatalf("retry: generation=%d length=%d error=%v", b.generation, len(again), err)
		}
	}
	checkRetry() // SQ refusal before a target acquired the suffix.
	c.state.receiving = inputInFlight
	if _, err := f.inputBuffer(c); err != ErrWouldBlock {
		t.Fatalf("overlapping receive: %v", err)
	}
	f.inputComplete(c, 0) // A target returned without any bytes.
	checkRetry()
	c.state.receiving = inputInFlight
	f.inputComplete(c, 1)
	c.cursor = c.length
	if _, err := f.inputBuffer(c); err != ErrWouldBlock || b.generation != last || b.end != 1 {
		t.Fatalf("next incarnation: generation=%d end=%d error=%v", b.generation, b.end, err)
	}
}

func TestNativeReceiveSuffixAcrossClose(t *testing.T) {
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1, Blocks: 4, Records: 4, InputBlocks: 2})
	rt, c := f.runtime, &f.conns[e.slot]
	conn := e.owner.lookup(e).admission.Conn
	rt.closing = make(map[Conn]struct{})
	rt.recvStarter = func(Conn) error { return ErrWouldBlock }
	check := func(phase inputPhase) {
		t.Helper()
		w := rt.snapshotWorld()
		if c.state.receiving != phase || hasConn(w.ReadingConns, conn) != (phase == inputInFlight) || !RuntimeWorldValid(w) {
			t.Fatalf("want phase %d, got %d with world %+v", phase, c.state.receiving, w)
		}
	}

	// Rotate, then append after three initialized bytes in the second block.
	full := len(c.inputs[0].data)
	c.inputs[0].end, c.inputs[0].generation = full, ^uint64(0)
	c.cursor, c.length = full, full
	if _, err := f.inputBuffer(c); err != nil || c.active != 1 {
		t.Fatalf("rotate to second block: active=%d, err=%v", c.active, err)
	}
	b := &c.inputs[1]
	copy(b.data[:], "abc")
	c.state.receiving = inputInFlight
	rt.onRecv(t.Context(), &uring.CQEView{Res: 3}, int32(conn))
	c.cursor = c.length
	for attempt := range 2 {
		if err := rt.startRecv(conn, &c.state); err != ErrWouldBlock {
			t.Fatalf("refusal %d: %v", attempt, err)
		}
		check(inputPrepared)
		if buf := rt.connBufs[conn]; len(buf) != full-3 || &buf[0] != &b.data[3] {
			t.Fatal("retry changed the writable suffix")
		}
		c.state.receiving = inputInFlight
		if attempt == 0 {
			rt.onRecv(t.Context(), &uring.CQEView{Res: -int32(zcall.EAGAIN)}, int32(conn))
			check(inputPrepared)
		}
	}
	suffix := rt.connBufs[conn]
	if !rt.beginClose(conn) || c.cursor != 0 || c.length != 0 {
		t.Fatal("logical close did not discard decoder input")
	}
	check(inputInFlight)
	copy(suffix, "de")
	rt.onRecv(t.Context(), &uring.CQEView{Res: 2}, int32(conn))
	check(inputIdle)
	if c.active != 1 || c.cursor != 3 || c.length != 5 || b.end != 5 || c.inputs[0].end != full {
		t.Fatalf("late completion: block=%d unread=[%d,%d) end=%d", c.active, c.cursor, c.length, b.end)
	}
	if got := string(b.data[:b.end]); got != "abcde" {
		t.Fatalf("late append changed the initialized prefix: %q", got)
	}
}

func TestNativeRotatePastExhaustedGeneration(t *testing.T) {
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1, Blocks: 4, Records: 4, InputBlocks: 3})
	c := &f.conns[e.slot]
	last := ^uint64(0)
	for i := range c.inputs {
		c.inputs[i].generation = last
	}
	full := len(c.inputs[0].data)
	c.inputs[0].end = full - 1
	c.cursor, c.length = full-1, full-1
	buf, err := f.inputBuffer(c)
	if err != nil || len(buf) != 1 || &buf[0] != &c.inputs[0].data[full-1] {
		t.Fatalf("final suffix length = %d, error = %v", len(buf), err)
	}
	f.inputComplete(c, 1)
	c.cursor = c.length
	if _, err := f.inputBuffer(c); err != ErrWouldBlock || c.active != 0 {
		t.Fatalf("all generations spent: active = %d, error = %v", c.active, err)
	}
	c.inputs[2].generation = last - 1
	buf, err = f.inputBuffer(c)
	if err != nil || c.active != 2 || len(buf) != full || &buf[0] != &c.inputs[2].data[0] {
		t.Fatalf("usable block: active = %d, length = %d, error = %v", c.active, len(buf), err)
	}
	if c.inputs[2].generation != last || c.inputs[0].generation != last || c.inputs[0].end != full {
		t.Fatal("rotation changed an exhausted block or wrapped the usable generation")
	}
}

func TestNativeSuffixAndRotationCorrespondence(t *testing.T) {
	f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Blocks: 4, Records: 4, InputBlocks: 4})
	c := &f.conns[e.slot]
	var loans [4]InputLoan
	var saved [4][]byte
	count, message := 0, -1
	var received []byte
	f.options.OnChunk = func(_ Endpoint, chunk InputChunk) {
		if chunk.Begin {
			message++
		}
		if message != 1 {
			return
		}
		received = append(received, chunk.Data...)
		if len(chunk.Data) != 0 && loans[chunk.block].charge.ledger == nil {
			loan, err := chunk.Retain()
			if err != nil {
				t.Fatal(err)
			}
			loans[chunk.block], saved[chunk.block] = loan, bytes.Clone(chunk.Data)
			count++
		}
	}
	payload := bytes.Repeat([]byte{0x65, 0x33, 0x99, 0xab}, 3000)
	var wire []byte
	for _, data := range [][]byte{bytes.Repeat([]byte{0x17}, 8172), payload} {
		var header [framer.MaxHeaderSize]byte
		n, _ := framer.EncodeHeader(header[:], uint64(len(data)), nil)
		wire = append(wire, header[:n]...)
		wire = append(wire, data...)
	}
	for _, value := range wire {
		buf, err := f.inputBuffer(c)
		if err != nil {
			t.Fatal(err)
		}
		// Rejected host admission keeps the exact writable suffix available.
		again, err := f.inputBuffer(c)
		if err != nil || &again[0] != &buf[0] {
			t.Fatal("rejection changed receive offset")
		}
		buf[0] = value
		c.state.receiving = inputInFlight
		f.inputComplete(c, 1)
		f.receive(context.Background(), c, &uring.CQEView{Res: 1})
		f.decode(c)
		for i, loan := range loans {
			if loan.charge.ledger != nil && !bytes.Equal(loan.Data(), saved[i]) {
				t.Fatal("retained range overwritten")
			}
		}
	}
	if !bytes.Equal(received, payload) || count < 2 || count > 3 {
		t.Fatalf("payload/packing mismatch: %d blocks", count)
	}
	p.state.stop(e)
	f.settled(c)
	p.state.settle(e)
	if p.Stats().Residents != 1 {
		t.Fatal("retired held input")
	}
	for _, loan := range loans {
		if loan.charge.ledger == nil {
			continue
		}
		if err := loan.Return(); err != nil {
			t.Fatal(err)
		}
		if err := loan.Return(); err != ErrClosed {
			t.Fatal("duplicate loan return")
		}
	}
	if p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
		t.Fatal("rotation debt leaked")
	}
}

// Two Retain calls name distinct tickets even on the same chunk. Exhaust both
// blocks, return an arbitrary subset, then ask the actual owner for its suffix.
func TestChunkLoanReturnSubsets(t *testing.T) {
	const all = 15
	for _, first := range []int{3, 5, 9} {
		for returned := 0; returned <= all; returned++ {
			group, chunks := first, 0
			var loans [4]InputLoan
			o := FramedOptions{Residents: 1, InputBlocks: 2, Quantum: 1, OnChunk: func(_ Endpoint, chunk InputChunk) {
				if !chunk.Begin || !chunk.End || len(chunk.Data) != 8189 {
					t.Fatal("expected one full-block frame")
				}
				for id := range loans {
					if group&(1<<id) != 0 {
						loan, err := chunk.Retain()
						if err != nil {
							t.Fatal(err)
						}
						loans[id] = loan
					}
				}
				chunks++
				group ^= all
			}}
			f, p, e := nativeStateOptions(t, o)
			c := &f.conns[e.slot]
			for i := range 2 {
				buf, err := f.inputBuffer(c)
				if err != nil || len(buf) != 8192 {
					t.Fatalf("full receive %d: %v", i, err)
				}
				buf[0], buf[1], buf[2], buf[3] = 0xfe, 0x1f, 0xfd, byte(i+1)
				c.state.receiving = inputInFlight
				f.inputComplete(c, len(buf))
				if !f.decode(c) {
					t.Fatal("full frame made no progress")
				}
			}
			if chunks != 2 || c.loans != 4 || c.inputs[0].loans != 2 || c.inputs[1].loans != 2 {
				t.Fatal("unexpected initial block pins")
			}
			left := 4
			for id, loan := range loans {
				if returned&(1<<id) != 0 {
					if err := loan.Return(); err != nil {
						t.Fatal(err)
					}
					if err := loan.Return(); err != ErrClosed {
						t.Fatalf("copied ticket returned twice: %v", err)
					}
					left--
				}
			}
			buf, err := f.inputBuffer(c)
			second := all ^ first
			ready := returned&first == first || returned&second == second
			if ready && (err != nil || len(buf) != 8192) || !ready && (err != ErrWouldBlock || buf != nil) ||
				c.loans != left || p.Stats().Used.Waiters != left {
				t.Fatalf("pair %04b, returns %04b: receive %v, loans %d, waiters %d", first, returned, err, c.loans, p.Stats().Used.Waiters)
			}
			if ready {
				wantBlock := 0
				if returned&second == second {
					wantBlock = 1 // The last receive left this block active.
				}
				if c.active != wantBlock {
					t.Fatalf("pair %04b, returns %04b: prepared block %d, want %d", first, returned, c.active, wantBlock)
				}
			}
			p.state.stop(e)
			f.settled(c)
			p.state.settle(e)
			for id, loan := range loans {
				if returned&(1<<id) == 0 {
					value := byte(2)
					if first&(1<<id) != 0 {
						value = 1
					}
					if p.Stats().Residents != 1 || loan.Data()[0] != value {
						t.Fatal("stop invalidated a held loan")
					}
					if err := loan.Return(); err != nil {
						t.Fatal(err)
					}
				}
			}
			if s := p.Stats(); s.Residents != 0 || s.Used != (Resources{}) {
				t.Fatalf("unsettled loan: %+v", s)
			}
		}
	}
}

// Both residents already have matched input before the first callback runs.
// A single-visit quantum makes admission of the second resident observable.
func TestFramedPumpShutdownCut(t *testing.T) {
	t.Run("initial", func(t *testing.T) { checkPumpShutdownCut(t, 0, 0) })
	t.Run("rotated", func(t *testing.T) { checkPumpShutdownCut(t, 2, 0) })
	t.Run("send first", func(t *testing.T) { checkPumpShutdownCut(t, 3, 0) })
	t.Run("offset read", func(t *testing.T) { checkPumpShutdownCut(t, 2, 1) })
	t.Run("offset send", func(t *testing.T) { checkPumpShutdownCut(t, 3, 1) })
}

func checkPumpShutdownCut(t *testing.T, start, lag int) {
	t.Helper()
	var seen []byte
	var r *Runtime
	f, err := NewFramed(FramedOptions{Residents: 2, InputBlocks: 2, Quantum: 1, OnChunk: func(_ Endpoint, c InputChunk) {
		seen = append(seen, c.Data...)
		if len(seen) == 1 {
			if err := r.Shutdown(); err != ErrWouldBlock {
				t.Fatal(err)
			}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(PolicyOptions[int]{Residents: 2, Inbound: 2, Reservations: 8, ControlReservations: 2,
		Budget: Resources{Bytes: 32768, Blocks: 4, Requests: 8}, ControlReserve: Resources{Requests: 4}})
	if err != nil {
		t.Fatal(err)
	}
	r = &Runtime{handler: NoopHandler{}, opts: RuntimeOptions{Policy: p, Framed: f},
		sends: make(map[Conn]*connSendState), connBufs: make(map[Conn][]byte)}
	p.state.runtime, f.runtime = r, r
	for i := range 2 {
		conn := Conn(i + 7)
		e, err := p.admit(Admission{Conn: conn})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.openEndpoint(conn, e); err != nil {
			t.Fatal(err)
		}
		c := &f.conns[e.slot]
		buf, err := f.inputBuffer(c)
		if err != nil {
			t.Fatal(err)
		}
		buf[0], buf[1] = 1, byte('a'+e.slot)
		c.state.receiving = inputInFlight
		f.inputComplete(c, 2)
	}
	f.pumpStart, f.readLag = start, lag
	slot := start / 2
	r.dispatchActive = true
	if !f.pump(context.Background()) || len(seen) != 1 || seen[0] != "ab"[slot] || f.conns[1-slot].cursor != 0 {
		t.Errorf("callback shutdown from direction %d: delivered %q, next cursor %d", start, seen, f.conns[1-slot].cursor)
	}
}

func TestChunkLoanIssuedView(t *testing.T) {
	var held []InputLoan
	var f *Framed
	var p *Policy[int]
	var e Endpoint
	f, p, e = nativeStateOptions(t, FramedOptions{Residents: 1, InputBlocks: 2, OnChunk: func(endpoint Endpoint, chunk InputChunk) {
		loan, err := chunk.Retain()
		if err != nil {
			t.Fatal(err)
		}
		c := &f.conns[e.slot]
		b := &c.inputs[c.active]
		cell := p.state.claims[loan.charge.slot]
		want := &b.data[2*len(held)+1]
		if endpoint != e || chunk.block != c.active || chunk.generation != b.generation || loan.chunk.owner != f ||
			loan.chunk.endpoint != e || loan.charge.ledger != e.owner || loan.charge.generation != cell.generation || !cell.live ||
			cell.amount != (Resources{Waiters: 1}) || cell.endpoint != e || &chunk.Data[0] != want || &loan.Data()[0] != want || cap(loan.Data()) != 1 {
			t.Fatal("issued view, backing generation or booked waiter differs from callback")
		}
		held = append(held, loan)
	}})
	c := &f.conns[e.slot]
	for i, data := range [][]byte{{1, 'a'}, {1, 'b'}, {1, 'c'}} {
		buf, err := f.inputBuffer(c)
		if err != nil {
			t.Fatal(err)
		}
		copy(buf, data)
		c.state.receiving = inputInFlight
		f.inputComplete(c, len(data))
		if !f.decode(c) || len(held) != i+1 {
			t.Fatal("missing loan")
		}
		if i == 1 {
			if err := held[0].Return(); err != nil {
				t.Fatal(err)
			}
		}
	}
	old, sibling, fresh := held[0], held[1], held[2]
	if old.charge.slot != fresh.charge.slot || old.charge.generation == fresh.charge.generation ||
		old.chunk.generation != fresh.chunk.generation || old.chunk.block != fresh.chunk.block {
		t.Fatal("the fixture must reuse a waiter slot within the same block generation")
	}
	if old.Return() != ErrClosed || p.Stats().Used.Waiters != 2 || c.loans != 2 || c.inputs[c.active].loans != 2 {
		t.Fatal("an old handle changed a later issuance")
	}
	if string(sibling.Data()) != "b" || string(fresh.Data()) != "c" || sibling.Return() != nil || fresh.Return() != nil {
		t.Fatal("surviving loan identity or data changed")
	}
}
