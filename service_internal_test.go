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
