// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"strconv"
	"testing"
)

func TestNativePumpServicesNeighborsUnderPressure(t *testing.T) {
	const residents, quantum = 3, 2
	p, err := NewPolicy(PolicyOptions[int]{Residents: residents, Inbound: residents,
		Reservations: 16, ControlReservations: residents,
		Budget: Resources{Bytes: 1 << 20, Blocks: 16, Requests: 12}, ControlReserve: Resources{Requests: 6}})
	if err != nil {
		t.Fatal(err)
	}
	var chunks, attempts [residents]int
	f, err := NewFramed(FramedOptions{Residents: residents, Quantum: quantum,
		OnChunk: func(e Endpoint, c InputChunk) {
			if !c.Begin || !c.End || c.Length != 0 {
				t.Fatal("unexpected empty-frame observation")
			}
			chunks[e.slot]++
		}})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{handler: NoopHandler{}, opts: RuntimeOptions{Policy: p, Framed: f},
		sends: make(map[Conn]*connSendState), connBufs: make(map[Conn][]byte)}
	p.state.runtime, f.runtime = r, r
	r.recvStarter = func(conn Conn) error { attempts[int(conn)-7]++; return ErrWouldBlock }
	for i := range residents {
		e, err := p.admit(Admission{Conn: Conn(i + 7)})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.openEndpoint(Conn(i+7), e); err != nil {
			t.Fatal(err)
		}
		c := &f.conns[e.slot]
		c.length = 1
		if i == 0 {
			c.length = 16 // Continuously ready neighbor exceeds a round's quantum.
		}
	}
	for round := 1; round <= 3; round++ {
		if !f.pump(context.Background()) {
			t.Fatal("lost the ready neighbor's progress")
		}
		if chunks != [residents]int{round * quantum, 1, 1} || attempts != [residents]int{0, round, round} {
			t.Fatalf("round %d: chunks=%v attempts=%v", round, chunks, attempts)
		}
	}
	for i := range f.conns {
		c := &f.conns[i]
		e := c.endpoint
		p.state.stop(e)
		f.settled(c)
		p.state.settle(e)
	}
	if p.Stats().Used != (Resources{}) || p.Stats().Residents != 0 {
		t.Fatal("service fixture did not retire")
	}
}

// Mask all ordinary contexts except the ones the next pump may consume.
// The held contexts return when this subtest finishes.
func leavePumpContexts(t *testing.T, b *Backend, free int) {
	t.Helper()
	for range free {
		slot := b.ring.ExtSQE()
		if slot == nil {
			t.Fatal("insufficient ordinary contexts for pump fixture")
		}
		defer b.ring.PutExtSQE(slot)
	}
	holdSpareContexts(t, b)
}

func TestNativePumpSendAdmission(t *testing.T) {
	for free, name := range []string{"no context", "one context", "two contexts"} {
		t.Run(name, func(t *testing.T) {
			h := newNativeWireHarnessMode(t, false, false, func(rt *Runtime) {
				// Leave the initial receive for the same sweep as the queued send.
				rt.recvStarter = func(Conn) error { return ErrWouldBlock }
			})
			rt, f := h.rt, h.rt.opts.Framed
			e := f.conns[0].endpoint
			conn := e.owner.lookup(e).admission.Conn
			received := 0
			f.options.OnChunk = func(Endpoint, InputChunk) { received++ }
			queueNativeByte(t, f, e)
			rt.recvStarter = nil

			t.Run("limited pool", func(t *testing.T) {
				leavePumpContexts(t, rt.backend, free)
				var wantErr error
				if free == 0 {
					wantErr = ErrWouldBlock
				}
				if err := rt.Poll(); err != wantErr {
					t.Fatalf("Poll = %v, want %v", err, wantErr)
				}
				checkIssued := func() {
					t.Helper()
					w := rt.snapshotWorld()
					reading, sending := rt.isReading(conn), hasConn(w.SendConns, conn)
					if reading != (free >= 1) || sending != (free >= 2) || h.finished != 0 {
						t.Fatalf("free=%d: reading=%t sending=%t settled=%d", free, reading, sending, h.finished)
					}
				}
				checkIssued()
				if free == 1 {
					// A completed receive returns the only context. Its rearm can
					// take that context again while the same send stays queued.
					for round := 1; round <= 2; round++ {
						if n, err := h.peer.Write([]byte{0}); err != nil || n != 1 {
							t.Fatalf("write empty frame = %d, %v", n, err)
						}
						pollNativeUntil(t, rt, func() bool { return received >= round })
						checkIssued()
					}
				}
			})
			pollNativeUntil(t, rt, func() bool { return h.finished == 1 })
			if h.err != nil {
				t.Fatal(h.err)
			}
		})
	}
}

func TestFramedReceiptServiceWindow(t *testing.T) {
	for _, tc := range []struct {
		length int
		slices []int32
	}{
		{0, []int32{1}},
		{1, []int32{1, 1}},
		{8192, []int32{3, 8192}},
		{8193, []int32{3, 8192, 1}},
		{16384, []int32{3, 8192, 8192}},
	} {
		t.Run(strconv.Itoa(tc.length), func(t *testing.T) {
			h := newNativeWireHarnessMode(t, false, false, func(rt *Runtime) {
				rt.recvStarter = func(Conn) error { return ErrWouldBlock }
			})
			rt, f := h.rt, h.rt.opts.Framed
			c := &f.conns[0]
			if err := f.End(c.endpoint, Input); err != nil {
				t.Fatal(err)
			}
			rt.recvStarter = nil
			f.options.OnReceipt = nil
			// Always reserve two blocks. Only the committed prefix needs service.
			d, err := f.Borrow(c.endpoint, 16384)
			if err != nil {
				t.Fatal(err)
			}
			record, err := d.Commit(tc.length)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := f.TrySend(c.endpoint, record)
			if err != nil {
				t.Fatal(err)
			}
			head := &c.records[receipt.accepted.slot]
			leavePumpContexts(t, rt.backend, 1)
			offset := 0
			for i, want := range tc.slices {
				t.Run("refuse-at-"+strconv.Itoa(offset), func(t *testing.T) {
					holdSpareContexts(t, rt.backend)
					if err := rt.Poll(); err != ErrWouldBlock || head.host || head.offset != offset {
						t.Fatalf("refused sweep: Poll=%v host=%t offset=%d, want %d", err, head.host, head.offset, offset)
					}
				})
				if err := rt.Poll(); err != nil || !head.host {
					t.Fatalf("admission at %d: Poll=%v host=%t", offset, err, head.host)
				}
				for _, cqe := range collectControlCQEs(t, rt.backend, 1) {
					// Even a completed final SEND needs owner dispatch to settle its receipt.
					if result, ok := receipt.Observe(); !ok || result != (SendResult{}) {
						t.Errorf("before dispatch at %d: receipt=%+v present=%t", offset, result, ok)
					}
					rt.handleExtCQE(t.Context(), &cqe)
					if cqe.Res != want {
						t.Fatalf("SEND at %d completed %d bytes, want %d", offset, cqe.Res, want)
					}
				}
				offset += int(want)
				expected := SendResult{}
				if i+1 == len(tc.slices) {
					expected = SendResult{Done: true, Released: true, Written: tc.length}
				}
				if result, ok := receipt.Observe(); !ok || result != expected || head.offset != offset {
					t.Fatalf("after %d bytes: receipt=%+v present=%t offset=%d, want %+v", offset, result, ok, head.offset, expected)
				}
			}
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestByteStreamEmptyHeadServiceWindow(t *testing.T) {
	for freeAt, name := range []string{"context on first visit", "context on second visit"} {
		t.Run(name, func(t *testing.T) {
			h := newNativeWireHarnessMode(t, false, true, nil)
			rt, stream := h.rt, h.rt.opts.Stream
			c := &stream.storage.conns[0]
			stream.storage.options.OnReceipt = nil
			d, err := stream.Borrow(c.endpoint, 1)
			if err != nil {
				t.Fatal(err)
			}
			record, err := d.Commit(0)
			if err != nil {
				t.Fatal(err)
			}
			empty, err := stream.TrySend(c.endpoint, record)
			if err != nil {
				t.Fatal(err)
			}
			next := queueNativeByte(t, stream.storage, c.endpoint)
			leavePumpContexts(t, rt.backend, 1)

			for visit := range 2 {
				t.Run("visit-"+strconv.Itoa(visit+1), func(t *testing.T) {
					if visit != freeAt {
						holdSpareContexts(t, rt.backend)
					}
					var wantErr error
					if visit == 1 && visit != freeAt {
						wantErr = ErrWouldBlock
					}
					if err := rt.Poll(); err != wantErr {
						t.Fatalf("Poll = %v, want %v", err, wantErr)
					}
					if got, ok := empty.Observe(); !ok || got != (SendResult{Done: true, Released: true}) {
						t.Fatalf("empty receipt = %+v, present=%t", got, ok)
					}
					if posted := c.records[next.accepted.slot].host; posted != (visit == 1 && visit == freeAt) {
						t.Fatalf("successor posted = %t on visit %d", posted, visit+1)
					}
				})
			}
			pollNativeUntil(t, rt, func() bool {
				result, _ := next.Observe()
				return result.Released
			})
			if got, ok := next.Observe(); !ok || got != (SendResult{Done: true, Released: true, Written: 1}) {
				t.Fatalf("successor receipt = %+v, present=%t", got, ok)
			}
			var wire [1]byte
			if n, err := h.peer.Read(wire[:]); err != nil || n != 1 || wire[0] != 'x' {
				t.Fatalf("peer read %d bytes %q, err=%v", n, wire, err)
			}
			if err := empty.Return(); err != nil {
				t.Fatal(err)
			}
			if err := next.Return(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
