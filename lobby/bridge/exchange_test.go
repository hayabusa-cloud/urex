// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"math"
	"sync"
	"testing"
	"unsafe"

	"code.hybscloud.com/urex/lobby"
)

func TestExchangeFields(t *testing.T) {
	if p, e := unsafe.Sizeof(payload{}), unsafe.Sizeof(exchange{}); p != 40 || e != 72 {
		t.Fatal("payload and exchange bytes", p, e)
	}
	s := lobby.Session{Slot: math.MaxUint32, Generation: math.MaxUint64}
	m := lobby.Membership{
		Session: s, Room: lobby.Room{Pool: 1<<31 + 1, Slot: 1<<31 + 2, Generation: 1<<63 + 3},
		Seat: 1<<31 + 4, Generation: 1<<63 + 5,
	}
	foreign := m
	foreign.Session = lobby.Session{Slot: 1<<31 + 6, Generation: 1<<63 + 7}
	for _, q := range []lobby.Request{
		{Op: lobby.Status}, {Op: lobby.Fill, Pool: m.Room.Pool},
		{Op: lobby.Join, Target: m.Room}, {Op: lobby.Leave, Seat: foreign},
	} {
		q.Sequence = math.MaxUint64
		var e exchange
		e.prepare(&q)
		d := lobby.Decision{Session: s, Sequence: q.Sequence, Result: lobby.OK, Membership: m, Decided: true}
		if q.Op == lobby.Leave {
			d.Result, d.Membership = lobby.Unavailable, lobby.Membership{}
		}
		e.complete(d.Result, d.Decided, d.Membership)
		if e.request() != q || !e.matches(&q) || e.reply(s) != d {
			t.Fatal(q, d, e.request(), e.reply(s))
		}
		// Valid copies must compare exactly even after the seat was written.
		for _, edit := range []func(*lobby.Request){
			func(p *lobby.Request) { p.Sequence-- },
			func(p *lobby.Request) { p.Pool++ },
			func(p *lobby.Request) { p.Target.Pool++ },
			func(p *lobby.Request) { p.Target.Slot++ },
			func(p *lobby.Request) { p.Target.Generation++ },
			func(p *lobby.Request) { p.Seat.Room.Pool++ },
			func(p *lobby.Request) { p.Seat.Room.Slot++ },
			func(p *lobby.Request) { p.Seat.Room.Generation++ },
			func(p *lobby.Request) { p.Seat.Seat++ },
			func(p *lobby.Request) { p.Seat.Generation++ },
			func(p *lobby.Request) { p.Seat.Session.Slot++ },
			func(p *lobby.Request) { p.Seat.Session.Generation++ },
		} {
			p := q
			edit(&p)
			if p.Valid() && e.matches(&p) {
				t.Fatal("coalesced distinct commands", q, p)
			}
		}
	}
}

func TestDuplicateDuringAnswer(t *testing.T) {
	fresh := func() *lobby.Lobby {
		l, err := lobby.New(2, []lobby.Pool{{Rooms: 1, Seats: 1}, {Rooms: 1, Seats: 1}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	direct := fresh()
	b, err := New(fresh(), 2, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	o := b.Origin(1)
	s, err := o.Claim(1)
	if err != nil || !b.Step(nil) || !o.StepReady(take) || direct.Claim(s, 1) != lobby.OK {
		t.Fatal("claim", s, err)
	}
	turn := func(q lobby.Request) lobby.Membership {
		t.Helper()
		want, delta := direct.Decide(s, q)
		if posted, err := o.Publish(s, q); !posted || err != nil {
			t.Fatal("publish", q, err)
		}
		// A different command may name more fields than the pending one.
		other := lobby.Request{Sequence: q.Sequence, Op: lobby.Leave, Seat: lobby.Membership{
			Session: s, Room: lobby.Room{Generation: 1}, Generation: 1,
		}}
		if q.Op == lobby.Leave {
			other = q
			other.Seat.Session.Generation++
		}
		// Keep both probes unordered with respect to completion under -race.
		var wg sync.WaitGroup
		var worked bool
		var change lobby.Change
		wg.Go(func() { worked = b.Step(func(x lobby.Change) { change = x }) })
		dup, sameErr := o.Publish(s, q)
		posted, diffErr := o.Publish(s, other)
		wg.Wait()
		if dup || sameErr != nil || posted || diffErr != ErrPending || !worked || change != delta {
			t.Fatal("outstanding", q, dup, sameErr, posted, diffErr, worked, change, delta)
		}
		var got lobby.Decision
		if !o.StepReady(func(d lobby.Decision) bool { got = d; return false }) || got != want || o.Runnable() {
			t.Fatal("first offer", q, got, want)
		}
		// Comparing the used fields alone would accept this malformed copy.
		bad := q
		if bad.Op == lobby.Fill {
			bad.Target.Generation = 1
		} else {
			bad.Pool = 1
		}
		if posted, err := o.Publish(s, bad); posted || err != ErrSession {
			t.Fatal("unused fields", bad, err)
		}
		if posted, err := o.Publish(s, q); posted || err != nil || !o.Wake(s) {
			t.Fatal("parked", q, err)
		}
		got = lobby.Decision{}
		if !o.StepReady(func(d lobby.Decision) bool { got = d; return true }) || got != want || o.Pending() {
			t.Fatal("retry", q, got, want)
		}
		return got.Membership
	}
	turn(lobby.Request{Op: lobby.Status, Sequence: 1})
	fill := lobby.Request{Op: lobby.Fill, Pool: 1, Sequence: 2}
	m := turn(fill)
	turn(fill)
	turn(lobby.Request{Op: lobby.Fill, Sequence: 2}) // Same sequence, different pool.
	turn(lobby.Request{Op: lobby.Join, Target: m.Room, Sequence: 3})
	turn(lobby.Request{Op: lobby.Status, Sequence: 4})
	turn(lobby.Request{Op: lobby.Leave, Seat: m, Sequence: 6}) // Gap.
	turn(lobby.Request{Op: lobby.Leave, Seat: m, Sequence: 5})
	turn(lobby.Request{Op: lobby.Join, Target: m.Room, Sequence: 6}) // Vacant.
	turn(lobby.Request{Op: lobby.Fill, Pool: 1, Sequence: 7})
	turn(lobby.Request{Op: lobby.Leave, Seat: m, Sequence: 8}) // Old incarnation.
	o.Stop()
	if !b.Step(nil) || !o.StepReady(take) || !o.Settled() {
		t.Fatal("retirement")
	}
}
