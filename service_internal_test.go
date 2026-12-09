// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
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
