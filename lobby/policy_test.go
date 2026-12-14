// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby_test

import (
	"math"
	"slices"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex/lobby"
)

func TestPolicySetupInputs(t *testing.T) {
	pools := []lobby.Pool{{Rooms: 1, Seats: 2}}
	var available uint32
	check := lobby.Require(func(c lobby.Candidate) bool {
		available = c.Available
		return false
	})
	layers := []lobby.Middleware{check, nil}
	layers[1] = func(next lobby.Policy) lobby.Policy {
		pools[0].Seats = 1
		layers[0] = lobby.Require(nil)
		return next
	}
	l, err := lobby.NewWithPolicy(1, pools, layers...)
	if err != nil {
		t.Fatal(err)
	}
	s := session(0)
	l.Claim(s, 1)
	d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill})
	if d.Result != lobby.Ineligible || available != 2 {
		t.Fatalf("first policy saw %d seats and returned %v", available, d.Result)
	}
}

func TestPolicyOrder(t *testing.T) {
	var calls string
	track := func(next lobby.Policy) lobby.Policy {
		inner := next.Eligible
		next.Eligible = func(c lobby.Candidate) bool {
			calls += "a"
			return c.Room.Slot != 0 && cove.Need(c, inner)
		}
		return next
	}
	l, err := lobby.NewWithPolicy(1, []lobby.Pool{{Rooms: 3, Seats: 2}},
		lobby.Prefer(nil),
		lobby.Prefer(func(c lobby.Candidate) uint64 {
			calls += "x"
			if c.Room.Slot == 1 {
				return math.MaxUint64
			}
			return 1
		}),
		track,
		lobby.Require(nil),
		lobby.Require(func(lobby.Candidate) bool { calls += "b"; return true }),
		lobby.Prefer(func(lobby.Candidate) uint64 { calls += "y"; return 1 }),
		lobby.Require(func(lobby.Candidate) bool { calls += "c"; return true }),
	)
	if err != nil {
		t.Fatal(err)
	}
	s := session(0)
	l.Claim(s, 1)
	d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill})
	// The first cost saturates on slot 1, so only slot 2 needs y.
	if d.Result != lobby.OK || d.Membership.Room.Slot != 2 || calls != "aabcxabcxy" {
		t.Fatal(d, calls)
	}
}

func TestPreferenceCeiling(t *testing.T) {
	prices := [...][3]uint64{
		{math.MaxUint64 - 1, 2, 0}, // Saturate instead of wrapping to zero.
		{2, 2, 2},                  // First finite price.
		{6, 0, 0},                  // Tie on the first term.
		{1, 5, 1},                  // Tie on the second term.
		{1, 2, 2},                  // Improve to five.
		{4, 1, 0},                  // Use the new ceiling.
	}
	var visits [len(prices)]int
	term := func(i int) lobby.Middleware {
		return lobby.Prefer(func(c lobby.Candidate) uint64 {
			visits[c.Room.Slot]++
			return prices[c.Room.Slot][i]
		})
	}
	l, err := lobby.NewWithPolicy(1, []lobby.Pool{{Rooms: len(prices), Seats: 1}}, term(0), term(1), term(2))
	if err != nil {
		t.Fatal(err)
	}
	s := session(0)
	l.Claim(s, 1)
	d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill})
	if d.Result != lobby.OK || d.Membership.Room.Slot != 4 || visits != [6]int{2, 3, 1, 2, 3, 2} {
		t.Fatal(d, visits)
	}
}

func TestPreferEffects(t *testing.T) {
	var slots []uint32
	read := kont.ExprPerform(kont.Ask[int]{})
	l, err := lobby.NewWithPolicy(5, []lobby.Pool{{Rooms: 4, Seats: 2}},
		lobby.Prefer(func(c lobby.Candidate) uint64 {
			if c.Player == 1 {
				return math.MaxUint64 // Skip all price queries on the first placement.
			}
			return 0
		}),
		lobby.PreferEffects(func(c lobby.Candidate) kont.Expr[uint64] {
			slots = append(slots, c.Room.Slot)
			return kont.ExprBind(read, func(n int) kont.Expr[uint64] {
				if n != int(c.Player)-1 {
					t.Fatal("committed admissions", n, c)
				}
				if c.Player == 5 && c.Room.Slot == 3 {
					return kont.ExprReturn(uint64(9))
				}
				// The history clause has already been consumed.
				return kont.ExprMap(read, func(int) uint64 {
					t.Fatal("resumed after an unanswered operation")
					return 0
				})
			})
		}, lobby.History(admissions(0))),
	)
	if err != nil {
		t.Fatal(err)
	}
	// Players 2 and 4 have only one live option. Player 3 sees only
	// unanswered prices. Player 5 has a finite offer on the last slot.
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	for i, want := range []uint32{0, 0, 1, 1, 3} {
		s := session(uint32(i))
		l.Claim(s, lobby.Player(i+1))
		d, x := l.Decide(s, q)
		if d.Result != lobby.OK || x.After.Room.Slot != want {
			t.Fatal(i, d, x)
		}
		if again, change := l.Decide(s, q); again != d || change != (lobby.Change{}) {
			t.Fatal(again, change)
		}
	}
	if !slices.Equal(slots, []uint32{1, 2, 3, 2, 3}) {
		t.Fatal("queried slots", slots)
	}
}

type toll struct {
	kont.Phantom[uint64]
	unit uint64
}

func TestBoundOperation(t *testing.T) {
	op := toll{unit: 1000}
	var slots []uint32
	wrong := lobby.Handle(func(cove.View[lobby.Candidate, latency]) uint64 {
		t.Fatal("matched by result type")
		return 0
	})
	first := lobby.Handle(func(v cove.View[lobby.Candidate, toll]) uint64 {
		slots = append(slots, v.Ctx.Room.Slot)
		return v.Value.unit * uint64(v.Ctx.Room.Slot+1)
	})
	shadow := lobby.Handle(func(cove.View[lobby.Candidate, toll]) uint64 {
		t.Fatal("skipped the first matching clause")
		return 0
	})
	clauses := []lobby.Clause{{}, wrong, first, shadow}
	ask := kont.ExprPerform(op)
	expr := lobby.PreferEffects(func(lobby.Candidate) kont.Expr[uint64] { return ask }, clauses...)
	bound := lobby.PreferOp(op, clauses...)
	clear(clauses)
	for _, rule := range []lobby.Middleware{expr, bound} {
		slots = slots[:0]
		p := rule(lobby.Policy{})
		for i, want := range []uint64{1000, 2000, 2500} {
			c := lobby.Candidate{Room: lobby.Room{Slot: uint32(i)}}
			if got := p.Cost(cove.Observe(c, uint64(2500))); got != want {
				t.Fatal(i, got, want)
			}
		}
		if !slices.Equal(slots, []uint32{0, 1, 2}) {
			t.Fatal(slots)
		}
	}
	p := lobby.PreferOp(op, wrong)(lobby.Policy{})
	p = lobby.RequireOp(invited{}, first)(p)
	c := lobby.Candidate{}
	if cove.Need(c, p.Eligible) || p.Cost(cove.Observe(c, uint64(math.MaxUint64))) != math.MaxUint64 {
		t.Fatal("unanswered operation")
	}
}

type vacant seated

func (n vacant) Observe() bool              { return n == 0 }
func (n vacant) Step(x lobby.Change) vacant { return vacant(seated(n).Step(x)) }

func TestBoundHistory(t *testing.T) {
	// A second answer would allow admission even when the first refuses.
	rule := lobby.RequireOp(kont.Ask[bool]{}, lobby.History(vacant(0)),
		lobby.Handle(func(cove.View[lobby.Candidate, kont.Ask[bool]]) bool { return true }))
	newOwner := func() *lobby.Lobby {
		t.Helper()
		l, err := lobby.NewWithPolicy(2, []lobby.Pool{{Rooms: 1, Seats: 2}}, rule)
		if err != nil {
			t.Fatal(err)
		}
		l.Claim(session(0), 1)
		l.Claim(session(1), 2)
		return l
	}
	l, other := newOwner(), newOwner()
	fill := lobby.Request{Sequence: 1, Op: lobby.Fill}
	if d, _ := l.Decide(session(0), fill); d.Result != lobby.OK {
		t.Fatal(d)
	}
	denied, _ := l.Decide(session(1), fill)
	if denied.Result != lobby.Ineligible {
		t.Fatal(denied)
	}
	if d, _ := other.Decide(session(1), fill); d.Result != lobby.OK {
		t.Fatal("shared history", d)
	}
	l.Retire(session(0))
	if d, x := l.Decide(session(1), fill); d != denied || x != (lobby.Change{}) {
		t.Fatal("replay", d, x)
	}
	fill.Sequence++
	if d, _ := l.Decide(session(1), fill); d.Result != lobby.OK {
		t.Fatal("retirement", d)
	}
}

type distance struct {
	kont.Phantom[int]
	slot uint32
}

func TestShallowPolicy(t *testing.T) {
	t.Run("expression", func(t *testing.T) {
		invite := kont.ExprPerform(invited{})
		twice := kont.ExprThen(invite, invite)
		checkShallow(t, func(c lobby.Candidate) kont.Expr[bool] {
			return kont.ExprBind(kont.ExprPerform(distance{slot: c.Room.Slot}), func(n int) kont.Expr[bool] {
				if n == 0 {
					return kont.ExprReturn(false)
				}
				return twice
			})
		})
	})
	t.Run("reified", func(t *testing.T) {
		checkShallow(t, func(c lobby.Candidate) kont.Expr[bool] {
			return kont.Reify(kont.Bind(kont.Perform(distance{slot: c.Room.Slot}), func(n int) kont.Eff[bool] {
				if n == 0 {
					return kont.Pure(false)
				}
				return kont.Then(kont.Perform(invited{}), kont.Perform(invited{}))
			}))
		})
	})
}

func checkShallow(t *testing.T, check func(lobby.Candidate) kont.Expr[bool]) {
	t.Helper()
	var calls string
	near := lobby.Handle(func(v cove.View[lobby.Candidate, distance]) int {
		calls += "d"
		if v.Ctx.Player != 7 || v.Value.slot != v.Ctx.Room.Slot {
			t.Fatal(v)
		}
		return int(v.Value.slot)
	})
	allow := lobby.Handle(func(cove.View[lobby.Candidate, invited]) bool {
		calls += "i"
		return true
	})
	// Room 0 asks for distance and refuses. Room 1 needs distance and
	// two invitations, in order, starting from a fresh list of clauses.
	for _, tc := range []struct {
		clauses []lobby.Clause
		want    lobby.Result
		trace   string
	}{
		{nil, lobby.Ineligible, ""},
		{[]lobby.Clause{{}, allow}, lobby.Ineligible, ""},
		{[]lobby.Clause{near, allow}, lobby.Ineligible, "ddi"},
		{[]lobby.Clause{allow, near, allow}, lobby.Ineligible, "ddi"},
		{[]lobby.Clause{near, allow, near, allow}, lobby.OK, "ddii"},
	} {
		calls = ""
		l, err := lobby.NewWithPolicy(1, []lobby.Pool{{Rooms: 2, Seats: 1}},
			lobby.RequireEffects(check, tc.clauses...))
		if err != nil {
			t.Fatal(err)
		}
		s := session(0)
		l.Claim(s, 7)
		q := lobby.Request{Sequence: 1, Op: lobby.Fill}
		d, x := l.Decide(s, q)
		if d.Result != tc.want || !d.Decided || (tc.want == lobby.OK && x.After.Room.Slot != 1) {
			t.Fatal(d, x, tc)
		}
		if again, change := l.Decide(s, q); again != d || change != (lobby.Change{}) || calls != tc.trace {
			t.Fatal(again, change, calls, tc)
		}
	}
}

type admissions int

func (n admissions) Observe() int { return int(n) }
func (n admissions) Step(x lobby.Change) admissions {
	if x.After.Generation != 0 {
		n++
	}
	return n
}

func TestPolicyHistory(t *testing.T) {
	// Reuse one declaration. Each owner gets its own current and lifetime counts.
	var got tempo.Pair[seated, int]
	read := kont.ExprPerform(kont.Ask[tempo.Pair[seated, int]]{})
	rule := lobby.RequireEffects(func(c lobby.Candidate) kont.Expr[bool] {
		if c.Player == 1 {
			return kont.ExprReturn(true) // A skipped clause must still see the change.
		}
		return kont.ExprMap(read, func(obs tempo.Pair[seated, int]) bool {
			got = obs
			return obs.Left == 0
		})
	}, lobby.History(tempo.Both(seated(0), admissions(0))))
	for range 2 {
		l, err := lobby.NewWithPolicy(2, []lobby.Pool{{Rooms: 1, Seats: 2}}, rule)
		if err != nil {
			t.Fatal(err)
		}
		a, b := session(0), session(1)
		l.Claim(a, 1)
		l.Claim(b, 2)
		fill := lobby.Request{Sequence: 1, Op: lobby.Fill}
		d, _ := l.Decide(a, fill)
		l.Decide(a, fill)
		l.Decide(a, lobby.Request{Sequence: 2, Op: lobby.Fill})
		if denied, _ := l.Decide(b, fill); denied.Result != lobby.Ineligible || got.Left != 1 || got.Right != 1 {
			t.Fatal("seated", denied, got)
		}
		l.Decide(a, lobby.Request{Sequence: 3, Op: lobby.Leave, Seat: d.Membership})
		if again, _ := l.Decide(b, fill); again.Result != lobby.Ineligible || got.Left != 1 {
			t.Fatal("replay", again, got)
		}
		fill.Sequence = 2
		if placed, _ := l.Decide(b, fill); placed.Result != lobby.OK || got.Left != 0 || got.Right != 1 {
			t.Fatal("leave", placed, got)
		}
		l.Retire(b)
		l.Retire(b)
		b.Generation++
		l.Claim(b, 2)
		fill.Sequence = 1
		if placed, _ := l.Decide(b, fill); placed.Result != lobby.OK || got.Left != 0 || got.Right != 2 {
			t.Fatal("retirement", placed, got)
		}
	}
}
