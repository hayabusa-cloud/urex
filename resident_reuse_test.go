// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex_test

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

func TestNativeResidentReuseWithSibling(t *testing.T) {
	var connected int
	handler := new(urex.ServeMux)
	handler.OnConnect(func(context.Context, urex.Conn) { connected++ })
	rt, frames, p := nativePolicyFixture(t, urex.FramedOptions{Residents: 2, Blocks: 2, Records: 1},
		handler, func(o *urex.PolicyOptions[int]) { o.Observations = 128 })
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	type client struct {
		endpoint urex.Endpoint
		fd       int
		peer     *net.TCPConn
	}
	connect := func() client {
		t.Helper()
		want := connected + 1
		conn, err := rt.Connect("tcp4", listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		pollLifetimeUntil(t, rt, func() bool { return connected == want })
		endpoint, ok := rt.Endpoint(conn)
		if !ok {
			t.Fatal("missing connected endpoint")
		}
		if err := listener.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		peer, err := listener.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		return client{endpoint, conn.Fd(), peer}
	}
	send := func(c client, payload byte) urex.Receipt {
		t.Helper()
		receipt, err := frames.TrySend(c.endpoint, nativeRecord(t, frames, c.endpoint, []byte{payload}))
		if err != nil {
			t.Fatal(err)
		}
		pollLifetimeUntil(t, rt, func() bool {
			result, ok := receipt.Observe()
			return ok && result == (urex.SendResult{Done: true, Released: true, Written: 1})
		})
		if err := c.peer.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var wire [2]byte
		if _, err := io.ReadFull(c.peer, wire[:]); err != nil || wire != [2]byte{1, payload} {
			t.Fatalf("received %x, %v", wire, err)
		}
		return receipt
	}

	old, sibling := connect(), connect()
	stale, foreign := send(old, 'a'), send(sibling, 'b')
	if err := stale.Return(); err != nil {
		t.Fatal(err)
	}
	pin, err := p.Reserve(old.endpoint, urex.Resources{})
	if err != nil {
		t.Fatal(err)
	}
	if err := frames.Abort(old.endpoint); err != nil {
		t.Fatal(err)
	}
	// Only the sibling's input and control requests remain after host settlement.
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Used.Requests == 4 })
	if s := p.Stats(); s.Residents != 2 || s.Outbound != 1 {
		t.Fatalf("zero-resource ticket failed to pin stopped resident: %+v", s)
	}
	if _, err := rt.Connect("tcp4", listener.Addr().String()); err != urex.ErrWouldBlock {
		t.Fatalf("Connect while resident is pinned: %v", err)
	}
	if err := pin.Return(); err != nil {
		t.Fatal(err)
	}
	next := connect()
	fresh := send(next, 'c')
	before := p.Stats()
	if _, ok := p.Local(old.endpoint); ok || old.endpoint == next.endpoint {
		t.Fatal("retired endpoint still grants local-state access")
	}
	if err := frames.Abort(old.endpoint); err != urex.ErrClosed {
		t.Fatalf("abort on old incarnation: %v", err)
	}
	if err := stale.Return(); err != urex.ErrClosed {
		t.Fatalf("old receipt: %v", err)
	}
	if err := pin.Return(); err != urex.ErrClosed {
		t.Fatalf("old reservation: %v", err)
	}
	if p.Stats() != before {
		t.Fatal("old capabilities changed the new residents")
	}
	for _, r := range []urex.Receipt{fresh, foreign} {
		if err := r.Return(); err != nil {
			t.Fatal(err)
		}
	}
	if p.Stats().Used.Receipts != 0 || p.Stats().Residents != 2 || p.Stats().Dropped != 0 {
		t.Fatal("surviving receipts or observations lost")
	}
	var events [128]urex.Observation
	var admissions []urex.Observation
	for _, event := range events[:p.DrainObservations(events[:])] {
		if event.Kind == urex.AdmittedObservation {
			admissions = append(admissions, event)
		}
	}
	if len(admissions) != 3 || admissions[0].Slot != admissions[2].Slot ||
		admissions[0].Slot == admissions[1].Slot || admissions[0].Generation != 1 ||
		admissions[1].Generation != 1 || admissions[2].Generation != 2 {
		t.Fatalf("admitted endpoints %+v", admissions)
	}
	t.Logf("descriptor numbers %d then %d; resident %d generations 1 and 2; sibling %d remained charged",
		old.fd, next.fd, admissions[0].Slot, admissions[1].Slot)
}
