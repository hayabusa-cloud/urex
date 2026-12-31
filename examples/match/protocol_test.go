// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package match_test

import (
	"slices"
	"strings"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex/dispatch"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
)

const allPaths = 1<<6 - 1

func TestLostReply(t *testing.T) {
	// One bit per attempt, most significant first.
	// Clear the last path bit so each pair differs at exactly one request.
	var runs [allPaths + 1][5]lobby.Decision
	for paths := range runs {
		table, err := match.New()
		if err != nil {
			t.Fatal(err)
		}
		runs[paths] = lostReply(t, table, paths)
		if paths != 0 {
			prior := paths & (paths - 1)
			if runs[paths] != runs[prior] {
				t.Fatalf("path masks %06b and %06b gave different decisions: %v vs %v", paths, prior, runs[paths], runs[prior])
			}
		}
	}
}

func TestSingleNameReplay(t *testing.T) {
	both, err := match.New()
	if err != nil {
		t.Fatal(err)
	}
	want := lostReply(t, both, 0)
	a := match.Access{Session: lobby.Session{Generation: 1}, Allowed: true}
	b := match.Access{Session: lobby.Session{Slot: 1, Generation: 1}, Allowed: true}
	attempts := []match.Access{a, b, {Session: a.Session}, a, b, b}
	limits := dispatch.Limits{PathBytes: len("/match/fill"), Depth: 2}
	for _, tc := range []struct {
		label   string
		limits  dispatch.Limits
		name    dispatch.Name
		paths   int
		omitted dispatch.Status
	}{
		{"code", dispatch.Limits{}, dispatch.Code(0x2101), 0, dispatch.Invalid},
		{"code-with-paths-enabled", limits, dispatch.Code(0x2101), 0, dispatch.Miss},
		{"path", limits, dispatch.Path("/match/fill"), allPaths, dispatch.Miss},
	} {
		t.Run(tc.label, func(t *testing.T) {
			r := dispatch.New[match.Access, match.Body, lobby.Request](tc.limits)
			var checks []match.Access
			r.Require(expr.Atom(func(a match.Access) bool {
				checks = append(checks, a)
				return a.Session.Generation != 0 && a.Allowed
			}))
			calls := 0
			r.Action(func(v cove.View[match.Access, match.Body]) lobby.Request {
				calls++
				return lobby.Request{Op: lobby.Fill, Sequence: v.Value.Sequence, Pool: v.Value.Pool}
			}, tc.name)
			table, err := r.Build()
			if err != nil {
				t.Fatal(err)
			}
			var data [match.MaxRequest]byte
			n := match.Encode(&data, lobby.Request{Sequence: 1, Op: lobby.Fill}, tc.paths == 0)
			if got, st := match.Decode(table, a, data[:n]); st != tc.omitted || got != (lobby.Request{}) || len(checks) != 0 || calls != 0 {
				t.Fatal("omitted name", got, st, checks, calls)
			}
			if got := lostReply(t, table, tc.paths); got != want || !slices.Equal(checks, attempts) || calls != len(want) {
				t.Fatal("single-name replay", got, checks, calls)
			}
		})
	}
}

func lostReply(t *testing.T, table *match.Protocol, paths int) [5]lobby.Decision {
	t.Helper()
	l, err := lobby.New(2, []lobby.Pool{{Rooms: 1, Seats: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := lobby.Session{Generation: 1}, lobby.Session{Slot: 1, Generation: 1}
	if l.Claim(a, 7) != lobby.OK || l.Claim(b, 8) != lobby.OK {
		t.Fatal("failed to claim both sessions")
	}
	var data [match.MaxRequest]byte
	ask := func(s lobby.Session, q lobby.Request, path bool) (lobby.Decision, lobby.Change) {
		t.Helper()
		n := match.Encode(&data, q, path)
		command, st := match.Decode(table, match.Access{Session: s, Allowed: true}, data[:n])
		clear(data[:])
		if st != dispatch.Hit || command != q {
			t.Fatalf("path mask %06b session %v decoded %v, %v", paths, s, command, st)
		}
		client := sess.ExprSendThen(command, sess.ExprRecvBind(sess.ExprCloseDone[lobby.Decision]))
		server := sess.ExprRecvBind(func(r lobby.Request) kont.Expr[lobby.Change] {
			d, x := l.Decide(s, r)
			return sess.ExprSendThen(d, sess.ExprCloseDone(x))
		})
		return sess.RunExpr(client, server)
	}
	deliver := func(answer lobby.Decision) lobby.Decision {
		t.Helper()
		wire := match.Reply(answer)
		reply, ok := match.ReadReply(wire[:])
		if !ok || reply != answer {
			t.Fatal(reply)
		}
		return reply
	}

	// Both replies are lost. Each client still awaits sequence one.
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	pending := tempo.Both(match.Pending{Session: a, Request: q}, match.Pending{Session: b, Request: q})
	won, enter := ask(a, q, paths&32 != 0)
	full, change := ask(b, q, paths&16 != 0)
	if won.Result != lobby.OK || enter != (lobby.Change{Player: 7, After: won.Membership}) ||
		full.Result != lobby.PoolFull || change != (lobby.Change{}) {
		t.Fatal(won, enter, full, change)
	}

	// A saved answer gives no authority to read it.
	n := match.Encode(&data, q, paths&8 != 0)
	if got, st := match.Decode(table, match.Access{Session: a}, data[:n]); st != dispatch.Denied || got != (lobby.Request{}) {
		t.Fatal("revoked retry", got, st)
	}
	seat, change := ask(a, q, paths&4 != 0)
	pending = pending.Step(deliver(seat))
	if p := pending.Observe(); p.Left != won || p.Right.Decided || change != (lobby.Change{}) {
		t.Fatal("winner retry", p, change)
	}
	if left := l.Retire(a); left != (lobby.Change{Player: 7, Before: won.Membership}) {
		t.Fatal(left)
	}

	// The seat is free. Recomputing the earlier refusal would now admit b.
	refusal, change := ask(b, q, paths&2 != 0)
	pending = pending.Step(deliver(refusal))
	if p := pending.Observe(); p.Right != full || p.Left != won || change != (lobby.Change{}) {
		t.Fatal("refusal retry", p, change)
	}
	q.Sequence++
	fresh, change := ask(b, q, paths&1 != 0)
	next := match.Pending{Session: b, Request: q}
	if got := next.Step(deliver(fresh)).Observe(); !got.Decided || got.Result != lobby.OK ||
		got.Membership.Room == won.Membership.Room || change != (lobby.Change{Player: 8, After: got.Membership}) {
		t.Fatal("fresh request", got, change)
	}
	return [5]lobby.Decision{won, full, seat, refusal, fresh}
}

func TestCodec(t *testing.T) {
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
	zero := strings.Repeat("\x00", 40)
	a := match.Access{Session: lobby.Session{Slot: 0x11121314, Generation: 0x15161718191a1b1c}, Allowed: true}
	m := lobby.Membership{
		Session: a.Session, Seat: 0x31323334, Generation: 0x35363738393a3b3c,
		Room: lobby.Room{Pool: 0x21222324, Slot: 0x25262728, Generation: 0x292a2b2c2d2e2f30},
	}
	for _, tc := range []struct {
		request         lobby.Request
		code, path, arg string
		generations     []int // Offsets in the argument.
	}{
		{lobby.Request{Op: lobby.Fill, Sequence: seq, Pool: m.Room.Pool}, "\x00\x21\x01", "\x0b/match/fill", pool, nil},
		{lobby.Request{Op: lobby.Join, Sequence: seq, Target: m.Room}, "\x00\x21\x02", "\x0b/match/join", room, []int{8}},
		{lobby.Request{Op: lobby.Leave, Sequence: seq, Seat: m}, "\x00\x21\x03", "\x0c/match/leave", seat, []int{4, 20, 32}},
		{lobby.Request{Op: lobby.Status, Sequence: seq}, "\x00\x21\x04", "\x0d/match/status", "", nil},
	} {
		for i, name := range []string{tc.code, tc.path} {
			table, err := match.New()
			if err != nil {
				t.Fatal(err)
			}
			var dst [match.MaxRequest]byte
			n := match.Encode(&dst, tc.request, i == 1)
			if want := number + name + tc.arg; string(dst[:n]) != want {
				t.Fatalf("request %x, want %x", dst[:n], want)
			}
			// Leave the table untouched during AllocsPerRun's warm-up.
			warmup := true
			decode := func() {
				if warmup {
					warmup = false
					return
				}
				if r, st := match.Decode(table, a, dst[:n]); st != dispatch.Hit || r != tc.request {
					t.Fatal(name, r, st)
				}
			}
			for _, runs := range []int{1, 100} {
				if got := testing.AllocsPerRun(runs, decode); got != 0 {
					t.Fatalf("name %q, %d runs: %v allocations", name, runs, got)
				}
			}
			for _, denied := range []match.Access{{Session: a.Session}, {Allowed: true}} {
				if got, st := match.Decode(table, denied, dst[:n]); st != dispatch.Denied || got != (lobby.Request{}) {
					t.Fatalf("name %q access %v returned %v, %v", name, denied, got, st)
				}
			}
			// All four zero-filled shapes decode to the same Body. Only
			// Status and Fill(0) may reach the guard, each at its own width.
			for _, arg := range []string{"", pool, room, seat, zero[:4], zero[:16], zero} {
				want := dispatch.Invalid
				if arg == tc.arg || tc.request.Op == lobby.Fill && arg == zero[:4] {
					want = dispatch.Denied
				}
				wire := []byte(number + name + arg)
				if got, st := match.Decode(table, match.Access{Session: a.Session}, wire); st != want || got != (lobby.Request{}) {
					t.Fatalf("name %q argument %x returned %v, %v, want %v", name, arg, got, st, want)
				}
			}
			// Zero one generation at a time, keeping the exact wire length.
			for _, offset := range tc.generations {
				wire := dst
				start := n - len(tc.arg) + offset
				clear(wire[start : start+8])
				if got, st := match.Decode(table, match.Access{}, wire[:n]); st != dispatch.Invalid || got != (lobby.Request{}) {
					t.Fatalf("name %q generation at %d returned %v, %v", name, offset, got, st)
				}
			}
			for j := 0; j <= n+1; j++ {
				d, st := match.Decode(table, a, dst[:j])
				if (st == dispatch.Hit) != (j == n) || j == n && d != tc.request {
					t.Fatal(tc.request, i, n, j, d, st)
				}
			}
		}
	}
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

func TestMalformedRequestPreservesAllowance(t *testing.T) {
	type view = cove.View[match.Access, match.Body]
	type handler = dispatch.Handler[match.Access, match.Body, lobby.Request]
	routes := dispatch.New[match.Access, match.Body, lobby.Request](dispatch.Limits{PathBytes: 24, Depth: 2})
	checks, calls := 0, 0
	routes.Require(expr.Atom(func(a match.Access) bool {
		checks++
		return a.Allowed
	}))
	routes.Use(func(next handler) handler {
		available := true
		return func(v view) lobby.Request {
			calls++
			if !available {
				return lobby.Request{}
			}
			available = false
			return next(v)
		}
	})
	fill := routes.Group()
	fill.RequireView(expr.Atom(func(v view) bool { return v.Value.Pool == 0 }))
	// Another protocol shares this action and its allowance. Its aliases
	// are valid in the table but have no meaning on the match wire.
	fill.Action(func(v view) lobby.Request {
		return lobby.Request{Op: lobby.Fill, Sequence: v.Value.Sequence, Pool: v.Value.Pool}
	}, dispatch.Code(0x2101), dispatch.Path("/match/fill"), dispatch.Code(0x2105), dispatch.Path("/match/x"))
	routes.Action(func(v view) lobby.Request {
		return lobby.Request{Op: lobby.Status, Sequence: v.Value.Sequence + 1}
	}, dispatch.Code(0x2104))
	table, err := routes.Build()
	if err != nil {
		t.Fatal(err)
	}

	a := match.Access{Session: lobby.Session{Generation: 1}, Allowed: true}
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	var dst [match.MaxRequest]byte
	for _, path := range []bool{false, true} {
		n := match.Encode(&dst, q, path)
		// A missing pool and pool zero both leave Body.Pool at zero.
		if r, st := match.Decode(table, a, dst[:n-4]); st != dispatch.Invalid || r != (lobby.Request{}) {
			t.Fatal("missing pool", path, r, st)
		}
		clear(dst[:8])
		if r, st := match.Decode(table, a, dst[:n]); st != dispatch.Invalid || r != (lobby.Request{}) {
			t.Fatal("zero sequence", path, r, st)
		}
	}
	if checks != 0 || calls != 0 {
		t.Fatal("malformed request reached dispatch", checks, calls)
	}
	const seq = "\x00\x00\x00\x00\x00\x00\x00\x01"
	for _, tc := range []struct {
		name string
		want dispatch.Status
	}{
		{"\x00\x21\x05", dispatch.Miss},
		{"\x08/match/x", dispatch.Miss},
		{"\x00\x21\x06", dispatch.Miss},
		{"\x08/match/y", dispatch.Miss},
		{"\x08/match/.", dispatch.Invalid},
	} {
		for _, arg := range []string{"", "\x00\x00\x00\x00"} {
			wire := []byte(seq + tc.name + arg)
			if r, st := match.Decode(table, a, wire); st != tc.want || r != (lobby.Request{}) || checks != 0 || calls != 0 {
				t.Fatal(tc, len(arg), r, st, checks, calls)
			}
			// A zero sequence makes even an unknown name an invalid request.
			clear(wire[:8])
			if r, st := match.Decode(table, a, wire); st != dispatch.Invalid || r != (lobby.Request{}) {
				t.Fatal("zero sequence", tc, r, st)
			}
		}
	}
	// Pool 1 is well formed. Both names must refuse it before spending the allowance.
	other := q
	other.Pool = 1
	for i, path := range []bool{false, true} {
		n := match.Encode(&dst, other, path)
		if r, st := match.Decode(table, a, dst[:n]); st != dispatch.Denied || r != (lobby.Request{}) || checks != i+1 || calls != 0 {
			t.Fatal("denied pool", path, r, st, checks, calls)
		}
	}
	checks = 0
	n := match.Encode(&dst, q, true)
	if r, st := match.Decode(table, a, dst[:n]); st != dispatch.Hit || r != q || checks != 1 || calls != 1 {
		t.Fatal("pool zero", r, st, checks, calls)
	}
	q.Op = lobby.Status
	n = match.Encode(&dst, q, true)
	if r, st := match.Decode(table, a, dst[:n]); st != dispatch.Miss || r != (lobby.Request{}) || checks != 1 || calls != 1 {
		t.Fatal("unbound path", r, st, checks, calls)
	}
	n = match.Encode(&dst, q, false)
	if r, st := match.Decode(table, a, dst[:n]); st != dispatch.Invalid || r != (lobby.Request{}) || checks != 2 || calls != 2 {
		t.Fatal("rewritten sequence", r, st, checks, calls)
	}
	// A direct lookup still sees the alias. Its wrapper suppresses the
	// second delegation, even though the table reports a hit.
	v := cove.Observe(a, match.Body{Sequence: 1})
	if r, st := table.Apply(dispatch.Code(0x2105), v); st != dispatch.Hit || r != (lobby.Request{}) || checks != 3 || calls != 3 {
		t.Fatal("shared allowance", r, st, checks, calls)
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
