// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package match_test

import (
	"strings"
	"testing"

	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex/dispatch"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
)

func TestLostReply(t *testing.T) {
	table, err := match.New()
	if err != nil {
		t.Fatal(err)
	}
	l, err := lobby.New(2, []lobby.Pool{{Rooms: 1, Seats: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := lobby.Session{Generation: 1}, lobby.Session{Slot: 1, Generation: 1}
	l.Claim(a, 7)
	l.Claim(b, 8)
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	pending := tempo.Both(match.Pending{Session: a, Request: q}, match.Pending{Session: b, Request: q})
	var data [match.MaxRequest]byte
	var first lobby.Decision
	for i, s := range []lobby.Session{a, b, a, b} {
		n := match.Encode(&data, q, i >= 2)
		if _, st := match.Decode(table, match.Access{Session: s}, data[:n]); st != dispatch.Denied {
			t.Fatal(st)
		}
		command, st := match.Decode(table, match.Access{Session: s, Allowed: true}, data[:n])
		clear(data[:])
		if st != dispatch.Hit || command != q {
			t.Fatal(command, st)
		}
		client := sess.ExprSendThen(command, sess.ExprRecvBind(sess.ExprCloseDone[lobby.Decision]))
		server := sess.ExprRecvBind(func(r lobby.Request) kont.Expr[lobby.Change] {
			d, x := l.Decide(s, r)
			return sess.ExprSendThen(d, sess.ExprCloseDone(x))
		})
		answer, x := sess.RunExpr(client, server)
		if i == 0 {
			first = answer
			if x.After.Generation == 0 {
				t.Fatal(x)
			}
			continue
		}
		if x != (lobby.Change{}) {
			t.Fatal("second change", x)
		}
		wire := match.Reply(answer)
		reply, ok := match.ReadReply(wire[:])
		if !ok || reply != answer {
			t.Fatal(reply)
		}
		pending = pending.Step(reply)
		if i == 1 && pending.Observe().Left.Decided {
			t.Fatal("advanced on another reply")
		}
	}
	if p := pending.Observe(); p.Left != first || p.Right.Result != lobby.PoolFull {
		t.Fatal(p)
	}
}

func TestCodec(t *testing.T) {
	table, err := match.New()
	if err != nil {
		t.Fatal(err)
	}
	// Distinct bytes make a field swap or byte-order change visible even if
	// both ends make the same mistake.
	const (
		seq     = 0x0102030405060708
		number  = "\x01\x02\x03\x04\x05\x06\x07\x08"
		session = "\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c"
		pool    = "\x21\x22\x23\x24"
		room    = pool + "\x25\x26\x27\x28\x29\x2a\x2b\x2c\x2d\x2e\x2f\x30"
		seat    = session + room + "\x31\x32\x33\x34\x35\x36\x37\x38\x39\x3a\x3b\x3c"
	)
	a := match.Access{Session: lobby.Session{Slot: 0x11121314, Generation: 0x15161718191a1b1c}, Allowed: true}
	m := lobby.Membership{
		Session: a.Session, Seat: 0x31323334, Generation: 0x35363738393a3b3c,
		Room: lobby.Room{Pool: 0x21222324, Slot: 0x25262728, Generation: 0x292a2b2c2d2e2f30},
	}
	for _, tc := range []struct {
		request         lobby.Request
		code, path, arg string
	}{
		{lobby.Request{Op: lobby.Fill, Sequence: seq, Pool: m.Room.Pool}, "\x00\x21\x01", "\x0b/match/fill", pool},
		{lobby.Request{Op: lobby.Join, Sequence: seq, Target: m.Room}, "\x00\x21\x02", "\x0b/match/join", room},
		{lobby.Request{Op: lobby.Leave, Sequence: seq, Seat: m}, "\x00\x21\x03", "\x0c/match/leave", seat},
		{lobby.Request{Op: lobby.Status, Sequence: seq}, "\x00\x21\x04", "\x0d/match/status", ""},
	} {
		for i, name := range []string{tc.code, tc.path} {
			var dst [match.MaxRequest]byte
			n := match.Encode(&dst, tc.request, i == 1)
			if want := number + name + tc.arg; string(dst[:n]) != want {
				t.Fatalf("request %x, want %x", dst[:n], want)
			}
			for j := 0; j <= n+1; j++ {
				d, st := match.Decode(table, a, dst[:j])
				if (st == dispatch.Hit) != (j == n) || j == n && d != tc.request {
					t.Fatal(tc.request, i, n, j, d, st)
				}
			}
			if got := testing.AllocsPerRun(100, func() { match.Decode(table, a, dst[:n]) }); got != 0 {
				t.Fatal(got)
			}
		}
	}
	zero := strings.Repeat("\x00", 40)
	d := lobby.Decision{Session: a.Session, Sequence: seq, Result: lobby.OK, Decided: true, Membership: m}
	for _, tc := range []struct {
		answer lobby.Decision
		wire   string
	}{
		{d, session + number + "\x01\x01" + seat},
		{lobby.Decision{Session: a.Session, Sequence: seq, Result: lobby.PoolFull, Decided: true}, session + number + "\x05\x01" + zero},
		{lobby.Decision{Session: a.Session, Result: lobby.OK}, session + zero[:8] + "\x01\x00" + zero},
	} {
		if reply := match.Reply(tc.answer); string(reply[:]) != tc.wire {
			t.Fatalf("reply %x, want %x", reply, tc.wire)
		}
		if got, ok := match.ReadReply([]byte(tc.wire)); !ok || got != tc.answer {
			t.Fatal(got)
		}
	}
	reply := match.Reply(d)
	reply[21] = 0
	if _, ok := match.ReadReply(reply[:]); ok {
		t.Fatal("uncommitted seat")
	}
}

func TestReplyCorrelation(t *testing.T) {
	p := match.Pending{Session: lobby.Session{Generation: 2}, Request: lobby.Request{Op: lobby.Fill, Sequence: 1}}
	d := lobby.Decision{Session: p.Session, Sequence: 1, Result: lobby.PoolFull, Decided: true}
	stale := d
	stale.Session.Generation--
	if p.Step(stale) != p {
		t.Fatal("stale reply")
	}
	for _, bad := range []lobby.Decision{
		{Session: p.Session, Result: lobby.OK, Decided: true},
		{Session: p.Session, Result: lobby.PoolFull},
		{Session: p.Session, Sequence: 1, Result: lobby.OK},
		{Session: p.Session, Sequence: 1, Result: lobby.StaleSession, Decided: true},
		{Session: p.Session, Sequence: 1, Result: lobby.Mismatch, Decided: true},
	} {
		wire := match.Reply(bad)
		if _, ok := match.ReadReply(wire[:]); ok || p.Step(bad) != p {
			t.Fatal(bad)
		}
	}
	if p.Step(d).Observe() != d {
		t.Fatal("domain refusal lost")
	}
}

func TestPendingMatchesOperation(t *testing.T) {
	s := lobby.Session{Generation: 1}
	m := lobby.Membership{Session: s, Room: lobby.Room{Generation: 2}, Generation: 3}
	empty, other, stale := lobby.Membership{}, m, m
	other.Room.Pool++
	stale.Room.Generation--
	join := lobby.Request{Sequence: 1, Op: lobby.Join, Target: m.Room}
	fill := lobby.Request{Sequence: 1, Op: lobby.Fill}
	leave := lobby.Request{Sequence: 1, Op: lobby.Leave, Seat: m}
	status := lobby.Request{Sequence: 1, Op: lobby.Status}
	for _, tc := range []struct {
		request lobby.Request
		result  lobby.Result
		seat    lobby.Membership
		want    bool
	}{
		{join, lobby.OK, m, true},
		{join, lobby.OK, stale, false},
		{join, lobby.PoolFull, empty, false},
		{join, lobby.Ineligible, empty, true},
		{fill, lobby.OK, m, true},
		{fill, lobby.OK, empty, false},
		{fill, lobby.OK, other, false},
		{fill, lobby.Conflict, empty, true},
		{leave, lobby.OK, empty, true},
		{leave, lobby.OK, m, false},
		{leave, lobby.Unavailable, empty, true},
		{status, lobby.OK, empty, true},
		{status, lobby.OK, m, true},
		{status, lobby.Unavailable, empty, false},
	} {
		p := match.Pending{Session: s, Request: tc.request}
		d := lobby.Decision{Session: s, Sequence: 1, Decided: true, Result: tc.result, Membership: tc.seat}
		wire := match.Reply(d)
		decoded, ok := match.ReadReply(wire[:])
		if !ok || decoded != d {
			t.Fatal("valid envelope", tc)
		}
		if got := p.Step(decoded); got.Observe().Decided != tc.want || !tc.want && got != p {
			t.Fatal(tc, got)
		}
	}
}

func TestDirectAndWireReplyValidation(t *testing.T) {
	s := lobby.Session{Generation: 1}
	p := match.Pending{Session: s, Request: lobby.Request{Sequence: 1, Op: lobby.Status}}
	d := lobby.Decision{Session: s, Sequence: 1, Decided: true, Result: lobby.OK}
	done := p.Step(d)
	d.Membership = lobby.Membership{Session: s, Room: lobby.Room{Generation: 1}, Generation: 1}
	if !done.Observe().Decided || done.Step(d) != done {
		t.Fatal("second answer replaced the first")
	}
	d.Membership.Session.Generation++
	wire := match.Reply(d)
	if _, ok := match.ReadReply(wire[:]); ok || p.Step(d) != p {
		t.Fatal("foreign seat accepted")
	}
}
