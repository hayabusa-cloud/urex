// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
)

type nativeWireHarness struct {
	rt            *Runtime
	peer          *sock.NetSocket
	input, output [33]byte
	finished      int
	err           error
}

func newNativeWireHarness(t testing.TB, direct bool) *nativeWireHarness {
	return newNativeWireHarnessMode(t, direct, false, nil)
}

func newNativeWireHarnessMode(t testing.TB, direct, raw bool, beforeAccept func(*Runtime)) *nativeWireHarness {
	t.Helper()
	h := &nativeWireHarness{input: [33]byte{32, 1, 2, 3}}
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, Reservations: 8, ControlReservations: 1,
		Budget: Resources{Bytes: 1 << 20, Blocks: 8, Records: 4, Spans: 12, Requests: 4, Receipts: 4, Waiters: 4}, ControlReserve: Resources{Requests: 2}})
	if err != nil {
		t.Fatal(err)
	}
	var f *Framed
	f, err = NewFramed(FramedOptions{Residents: 1, Blocks: 4, Records: 4,
		OnChunk: func(e Endpoint, c InputChunk) {
			if !c.Begin || !c.End || len(c.Data) != 32 {
				h.err = ErrInvalidParam
				return
			}
			if direct {
				h.err = directNativeEcho32(f, e, c.Data)
				return
			}
			d, err := f.Borrow(e, 32)
			if err != nil {
				h.err = err
				return
			}
			copy(d.Bytes(0), c.Data)
			r, err := d.Commit(32)
			if err != nil {
				h.err = err
				return
			}
			_, h.err = f.TrySend(e, r)
		}, OnReceipt: func(r Receipt) {
			s, _ := r.Observe()
			if s.Err != nil {
				h.err = s.Err
			}
			if err := r.Return(); err != nil {
				h.err = err
			}
			h.finished++
		}})
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultRuntimeOptions()
	opts.Policy, opts.Framed = p, f
	if raw {
		// Select the raw realization before binding or activating this owner.
		f.stream = &ByteStream{storage: f, onData: func(e Endpoint, chunk StreamChunk) {
			d, err := f.Borrow(e, len(chunk.Bytes()))
			if err != nil {
				h.err = err
				return
			}
			copy(d.Bytes(0), chunk.Bytes())
			r, err := d.Commit(len(chunk.Bytes()))
			if err != nil {
				h.err = err
				return
			}
			_, h.err = f.TrySend(e, r)
		}}
		opts.Framed, opts.Stream = nil, f.stream
	}
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	h.rt, err = NewRuntime(NoopHandler{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := sock.UnixSocketPair()
	if err != nil {
		h.rt.Stop()
		t.Fatal(err)
	}
	h.peer = pair[1]
	t.Cleanup(func() {
		if err := h.rt.Shutdown(); err != nil {
			t.Error(err)
		}
		_ = h.peer.Close()
	})
	if err := h.rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if beforeAccept != nil {
		beforeAccept(h.rt)
	}
	h.rt.onAccept(context.Background(), &uring.CQEView{Res: pair[0].FD().Raw(), Flags: uring.IORING_CQE_F_MORE}, -1)
	return h
}

func (h *nativeWireHarness) cycle() {
	goal := h.finished + 1
	n, err := h.peer.Write(h.input[:])
	if err != nil || n != len(h.input) {
		panic("native fixture write")
	}
	received := 0
	for h.finished < goal || received < len(h.output) {
		if err := h.rt.Poll(); err != nil && err != ErrWouldBlock {
			panic(err)
		}
		if received < len(h.output) {
			n, err := h.peer.Read(h.output[received:])
			if n > 0 {
				received += n
			}
			if err != nil && err != ErrWouldBlock {
				panic(err)
			}
		}
		if h.err != nil {
			panic(h.err)
		}
	}
	if h.output != h.input {
		panic("native wire mismatch")
	}
}

func BenchmarkNativeFramedRoundTrip32(b *testing.B) {
	for _, direct := range []bool{false, true} {
		name := "Capability"
		if direct {
			name = "Direct"
		}
		b.Run(name, func(b *testing.B) {
			h := newNativeWireHarness(b, direct)
			b.ReportAllocs()
			b.SetBytes(32)
			b.ResetTimer()
			for range b.N {
				h.cycle()
			}
		})
	}
}

// Hold both kinds of context busy throughout each run. The paired
// cases differ only in whether a read and a write share a visit.
func BenchmarkNativePumpPressure(b *testing.B) {
	for _, tc := range []struct {
		name                  string
		residents, start, lag int
	}{
		{"ReadFirst", 1, 0, 0},
		{"SendFirst", 1, 1, 0},
		{"AlignedPair", 2, 0, 0},
		{"OffsetPair", 2, 0, 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			rt, f, _ := newReceiptRuntime(b, tc.residents)
			acceptPumpReaders(b, rt)
			receipts := make([]Receipt, tc.residents)
			for i := range receipts {
				receipts[i] = queueNativeByte(b, f, f.conns[i].endpoint)
			}
			f.pumpStart, f.readLag = tc.start, tc.lag
			withPumpSupply(b, rt, 0, false, func() {
				b.ReportAllocs()
				for b.Loop() {
					if f.pump(rt.ctx) {
						b.Fatal("unexpected progress without request contexts")
					}
				}
				if f.pumpStart != tc.start || f.readLag != tc.lag {
					b.Fatal("pressure changed the order")
				}
				for i := range f.conns {
					c := &f.conns[i]
					if c.state.receiving != inputPrepared || c.head < 0 || c.records[c.head].host {
						b.Fatal("pressure changed the pending requests")
					}
				}
			})
			for _, receipt := range receipts {
				pollNativeUntil(b, rt, func() bool {
					got, ok := receipt.Observe()
					return ok && got.Released
				})
				if err := receipt.Return(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestNativeFramedFreshIOAllocations(t *testing.T) {
	h := newNativeWireHarness(t, false)
	if n := FirstUseAllocs(h.cycle); n != 0 {
		t.Fatalf("fresh native I/O allocations %v", n)
	}
	if n := testing.AllocsPerRun(100, h.cycle); n != 0 {
		t.Fatalf("native I/O allocations %v", n)
	}
}

func TestByteStreamFreshIOAllocations(t *testing.T) {
	h := newNativeWireHarnessMode(t, false, true, nil)
	if n := FirstUseAllocs(h.cycle); n != 0 {
		t.Fatalf("fresh raw I/O allocations %v", n)
	}
	if n := testing.AllocsPerRun(100, h.cycle); n != 0 {
		t.Fatalf("raw I/O allocations %v", n)
	}
}

func BenchmarkNativeByteStreamRoundTrip33(b *testing.B) {
	h := newNativeWireHarnessMode(b, false, true, nil)
	b.ReportAllocs()
	b.SetBytes(33)
	b.ResetTimer()
	for range b.N {
		h.cycle()
	}
}

// Direct realization of the same 32-byte construction/admission plan. The
// fixture establishes owner, shape and connected-state preconditions; quota,
// deadline and guard checks, payload copy, FIFO order and receipt return remain.
// The shared pump keeps kernel operations and their lifetimes identical. This
// compares this fixed callback fragment, not arbitrary profiles or interpreters.
func directNativeEcho32(f *Framed, e Endpoint, data []byte) error {
	c := &f.conns[e.slot]
	if c.outputEnd || f.runtime.isStopping() || !e.owner.slots[e.slot].life.live() {
		return ErrClosed
	}
	if c.record < 0 || c.freeN == 0 {
		return ErrWouldBlock
	}
	charge, err := e.owner.reserve(e, Resources{Bytes: 8200, Blocks: 1, Records: 1, Spans: 2, Receipts: 1}, false)
	if err != nil {
		return err
	}
	i := c.record
	r := &c.records[i]
	c.record = r.next
	r.generation++
	if r.generation == 0 {
		_ = charge.Return()
		return ErrWouldBlock
	}
	c.freeN--
	r.blocks[0] = c.free[c.freeN]
	r.phase, r.count, r.size, r.length, r.offset, r.next = frameSealed, 1, 32, 32, 0, -1
	r.charge, r.result, r.host = charge, SendResult{}, false
	copy(c.blocks[r.blocks[0]][:32], data)
	r.header[0], r.headerLen = 32, 1
	if err := f.runtime.opts.Policy.check(e, SendFrontier, time.Now()); err != nil {
		e.owner.abort(e, err)
		f.returnRecord(c, i)
		return err
	}
	r.phase = frameQueued
	if c.tail < 0 {
		c.head = i
	} else {
		c.records[c.tail].next = i
	}
	c.tail = i
	return nil
}
