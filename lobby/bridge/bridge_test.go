// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
)

func owner(t testing.TB, loops, slots, depth int) *Owner {
	t.Helper()
	l, err := lobby.New(loops*slots, []lobby.Pool{{Rooms: 1, Seats: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(l, loops, slots, depth)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func take(lobby.Decision) bool { return true }

func TestPolicyReplay(t *testing.T) {
	var grants, costs, changes int
	allowed := false
	preferred := uint32(1)
	l, err := lobby.NewWithPolicy(1, []lobby.Pool{{Rooms: 2, Seats: 1}},
		lobby.RequireEffects(
			func(lobby.Candidate) kont.Expr[bool] { return kont.ExprPerform(kont.Ask[bool]{}) },
			lobby.Handle(func(v cove.View[lobby.Candidate, kont.Ask[bool]]) bool {
				grants++
				return v.Ctx.Player == 7 && allowed
			}),
		),
		lobby.Prefer(func(c lobby.Candidate) uint64 {
			costs++
			if c.Player == 7 && c.Room.Slot == preferred {
				return 0
			}
			return 1
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(l, 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	o := b.Origin(0)
	s, err := o.Claim(7)
	if err != nil || !b.Step(nil) || !o.Step(take) {
		t.Fatal("claim", err)
	}
	fill := func(seq uint64) (d lobby.Decision) {
		t.Helper()
		if err := o.Submit(s, lobby.Request{Sequence: seq, Op: lobby.Fill}); err != nil {
			t.Fatal(err)
		}
		if !b.Step(func(lobby.Change) { changes++ }) || !o.Step(func(reply lobby.Decision) bool {
			d = reply
			return true
		}) || !d.Decided {
			t.Fatal("missing decision", seq)
		}
		return d
	}
	denied := fill(1)
	allowed = true
	if d := fill(1); d != denied || d.Result != lobby.Ineligible || grants != 2 || costs != 0 || changes != 0 {
		t.Fatal(d, grants, costs, changes)
	}
	placed := fill(2)
	preferred = 0
	if d := fill(2); d != placed || d.Result != lobby.OK || d.Membership.Room.Slot != 1 || grants != 4 || costs != 2 || changes != 1 {
		t.Fatal(d, grants, costs, changes)
	}
	o.Stop()
	var retired lobby.Change
	if !b.Step(func(x lobby.Change) { retired = x }) || !o.Step(take) || !o.Settled() || retired.Before != placed.Membership {
		t.Fatal("retirement", retired)
	}
}

// Walk children in logical order, independently of the rank arithmetic.
// A padding leaf or a retired slot still on loan belongs to neither set.
func checkSlotIndex(t *testing.T, o *Origin) {
	t.Helper()
	free, open := o.index.free(), o.index.open()
	next := 0
	var visit func(int) (bool, bool)
	visit = func(node int) (bool, bool) {
		if node >= len(free) {
			next++
			if next > len(o.slots) {
				return false, false
			}
			a := &o.slots[next-1]
			return a.phase == vacant && a.pending == 0, a.phase != vacant && a.phase != retiring
		}
		var f, w uint64
		for bit := range 64 {
			canClaim, canWithdraw := visit(64*node + 1 + bit)
			if !canClaim {
				f |= 1 << bit
			}
			if !canWithdraw {
				w |= 1 << bit
			}
		}
		if free[node] != f || open[node] != w {
			t.Fatalf("word %d: got %x/%x, want %x/%x", node, free[node], open[node], f, w)
		}
		return f != math.MaxUint64, w != math.MaxUint64
	}
	visit(0)
	if next < len(o.slots) || next-len(o.slots) >= 63 && len(free) > 1 {
		t.Fatal("unexpected leaf count", next, len(o.slots))
	}
}

// Reconstruct the obligations independently of the ticket and ready queues.
func checkOrigin(t *testing.T, o *Origin) {
	t.Helper()
	checkSlotIndex(t, o)
	var grants, claims uint64
	var work bool
	seen := make([]bool, len(o.exchanges)+1)
	mark := func(id credit) {
		if seen[id] {
			t.Fatal("duplicate credit", id)
		}
		seen[id] = true
	}
	for i, a := range o.slots {
		if a.generation > o.published.Load() {
			t.Fatal("unpublished generation", i, a)
		}
		switch a.phase {
		case claiming:
			claims++
		case granted:
			grants++
		case retiring:
			work = true
		}
		if a.pending != 0 {
			if e := o.exchange(a.pending); int(e.slot) != i {
				t.Fatal("wrong credit binding", i, e.slot)
			}
			work = true
			mark(a.pending)
		}
	}
	for id := o.free; id != 0; id = o.exchange(id).next {
		mark(id)
	}
	for id, ok := range seen[1:] {
		if !ok {
			t.Fatal("lost credit", id+1)
		}
	}
	if grants != uint64(o.grants) || claims != uint64(o.provisional) || work != o.Pending() || o.Settled() != (!work && grants == 0) {
		t.Fatal("inconsistent obligations", grants, claims, work)
	}
}

func TestVacancies(t *testing.T) {
	for _, n := range []int{1, 2, 63, 64, 65, 66, 126, 127, 128, 4033, 4034, 4095, 4096, 4097, 262145} {
		var origins [3]Origin
		initSlotIndexes(origins[:], n)
		v := origins[1].index
		words := len(v.free())
		if words < 1 || 63*words+1 < n || words > 1 && 63*(words-1)+1 >= n {
			t.Fatal("unexpected size", n, words)
		}
		if i, ok := v.withdraw(); ok {
			t.Fatal(n, "initial open slot", i)
		}
		free := make([]bool, n)
		for i := range free {
			free[i] = true
		}
		drain := func() {
			for i, available := range free {
				if !available {
					continue
				}
				if got, ok := v.claim(); !ok || int(got) != i {
					t.Fatal(n, "want", i, "got", got, ok)
				}
				free[i] = false
			}
			if got, ok := v.claim(); ok {
				t.Fatal(n, "extra slot", got)
			}
		}
		drain()
		for i := n - 1; i >= 0; i -= 3 {
			v.close(uint32(i))
			v.release(uint32(i))
			free[i] = true
		}
		drain()
		for i := range n {
			if got, ok := v.withdraw(); !ok || int(got) != i {
				t.Fatal(n, "open", i, got, ok)
			}
		}
		if _, ok := v.withdraw(); ok {
			t.Fatal(n, "extra open slot")
		}
		for _, j := range []int{0, 2} {
			if i, ok := origins[j].index.claim(); !ok || i != 0 {
				t.Fatal(n, "neighbor changed", j, i, ok)
			}
		}
	}
}

func TestSparseStop(t *testing.T) {
	const slots = 4097
	b := owner(t, 2, slots, 1)
	o := b.Origin(1)
	for i := range slots {
		if _, err := o.Claim(lobby.Player(i + 1)); err != nil || !b.Step(nil) || !o.Step(take) {
			t.Fatal("claim", i, err)
		}
	}
	for i := range uint32(slots) {
		switch i {
		case 0, 63, 64, 4096:
			continue
		}
		o.Retire(o.session(i))
		if !b.Step(nil) || !o.Step(take) {
			t.Fatal("retirement", i)
		}
	}
	// Keep one acknowledgment unread. The remaining tickets straddle
	// the ring boundary and must include each open slot exactly once.
	startAt(o, 2*o.order.capacity-2)
	o.Retire(o.session(63))
	if !b.Step(nil) {
		t.Fatal("missing retirement")
	}
	checkOrigin(t, o)
	// Make every hint observable, including any sent by a repeated Stop.
	hints := make(chan struct{}, 4)
	o.word.notify = hints
	o.Seal()
	o.Stop()
	o.Stop()
	checkOrigin(t, o)
	if len(hints) != 1 || o.published.Load()-o.observed != 4 {
		t.Fatal("retirement batch", len(hints), o.published.Load()-o.observed)
	}
	for j, i := range []uint32{63, 0, 64, 4096} {
		got, e := o.resolve(o.order.get(o.observed))
		if got != i || e != nil {
			t.Fatal("ticket", j, got, e)
		}
		if j > 0 && !b.Step(nil) || !o.Step(take) {
			t.Fatal("missing acknowledgment", j)
		}
	}
	if b.Step(nil) || !o.Settled() {
		t.Fatal("incomplete stop")
	}
	checkOrigin(t, o)
}

func TestStopDuringRefusal(t *testing.T) {
	b := owner(t, 1, 4, 3)
	o := b.Origin(0)
	startAt(o, math.MaxUint64-6)
	claim := func() lobby.Session {
		s, err := o.Claim(1)
		if err != nil || !b.Step(nil) {
			t.Fatal("claim", err)
		}
		return s
	}
	claim()
	o.Step(take)
	parked := claim()
	o.StepReady(func(lobby.Decision) bool { return false })
	current := claim()
	o.StepReady(func(d lobby.Decision) bool {
		if d.Session != current || d.Result != lobby.Conflict {
			t.Fatal(d)
		}
		// This last refusal is answered but unobserved. Stop must
		// retire it along with the grant, using both final positions.
		claim()
		o.Stop()
		checkOrigin(t, o)
		if o.published.Load() != math.MaxUint64 || o.slots[parked.Slot].pending != 0 ||
			o.slots[current.Slot].pending != o.offering || o.offering == 0 {
			t.Fatal("wrong withdrawal or borrow")
		}
		return false
	})
	checkOrigin(t, o)
	if !b.Step(nil) || !b.Step(nil) || b.Step(nil) {
		t.Fatal("expected two retirements")
	}
	for range 3 {
		if !o.Step(func(lobby.Decision) bool { t.Fatal("offer after stop"); return false }) {
			t.Fatal("missing return")
		}
	}
	checkOrigin(t, o)
	if !o.Settled() {
		t.Fatal("incomplete stop")
	}
}

func TestClaimSlotOrder(t *testing.T) {
	const n = 66
	b := owner(t, 2, n, 1)
	o := b.Origin(1) // Exercise a nonzero offset into the lobby's slots.
	claim := func(i int, generation uint64) {
		s, err := o.Claim(lobby.Player(i + 1))
		want := lobby.Session{Slot: uint32(n + i), Generation: generation}
		if err != nil || s != want || !b.Step(nil) || !o.Step(take) || o.lookup(s) == nil {
			t.Fatal(want, s, err)
		}
	}
	for i := range n {
		claim(i, 1)
	}
	for _, i := range []uint32{65, 0, 64} {
		o.Retire(o.session(i))
		if !b.Step(nil) {
			t.Fatal("retirement", i)
		}
	}
	if _, err := o.Claim(1); err != iox.ErrWouldBlock {
		t.Fatal("used a slot before observing its acknowledgment", err)
	}
	for range 3 {
		if !o.Step(take) {
			t.Fatal("missing acknowledgment")
		}
	}
	checkOrigin(t, o)
	for _, i := range []int{0, 64, 65} {
		claim(i, 2)
	}
	o.Stop()
	for b.Step(nil) {
		o.Step(take)
	}
	checkOrigin(t, o)
	if !o.Settled() {
		t.Fatal("outstanding claim")
	}
}

func TestFullTicketInterval(t *testing.T) {
	for n := 1; n <= 4; n++ {
		for d := 1; d <= n; d++ {
			b := owner(t, 1, n, d)
			o := b.Origin(0)
			sessions := make([]lobby.Session, n)
			for i := range sessions {
				s, err := o.Claim(lobby.Player(i + 1))
				if err != nil || !b.Step(nil) || !o.Step(take) {
					t.Fatal(i, err)
				}
				sessions[i] = s
			}
			q := lobby.Request{Sequence: 1, Op: lobby.Fill}
			for i := range d {
				if err := o.Submit(sessions[i], q); err != nil {
					t.Fatal(err)
				}
			}
			if d < n && o.Submit(sessions[d], q) != iox.ErrWouldBlock {
				t.Fatal("no backpressure")
			}
			if o.Submit(sessions[0], q) != nil || o.Submit(sessions[0], lobby.Request{Sequence: 1, Op: lobby.Status}) != ErrPending {
				t.Fatal("duplicate")
			}
			o.Stop()
			checkOrigin(t, o)
			if len(o.exchanges) != d || o.order.capacity != uint64(d+n) || o.published.Load()-o.observed != uint64(d+n) || o.answered.Load() != o.observed {
				t.Fatal("expected one full interval of requests")
			}
			changes := 0
			var placed lobby.Membership
			for i := range d + n {
				if !b.Step(func(x lobby.Change) {
					if changes == 0 {
						placed = x.After
					}
					changes++
				}) {
					t.Fatal("missing request")
				}
				if o.answered.Load()-o.observed != uint64(i+1) || o.published.Load()-o.observed != uint64(d+n) {
					t.Fatal("answer consumed a ticket", i)
				}
			}
			if b.Step(nil) || changes != 2 {
				t.Fatal("extra request", changes)
			}
			// The owner has retired the seat, but the origin has yet to
			// observe the original successful placement.
			answer := o.exchange(o.slots[0].pending).reply(o.session(0))
			want := lobby.Decision{Session: sessions[0], Sequence: q.Sequence, Result: lobby.OK, Decided: true, Membership: placed}
			if placed.Session != sessions[0] || answer != want {
				t.Fatal("retirement overwrote an unread answer", answer, want)
			}
			for range d + n {
				if o.Settled() || !o.Runnable() || !o.Step(func(lobby.Decision) bool { t.Fatal("post stop offer"); return false }) {
					t.Fatal("missing return")
				}
				checkOrigin(t, o)
			}
			if !o.Settled() || o.Pending() || o.Runnable() || o.observed != o.published.Load() {
				t.Fatal("charge leaked")
			}
		}
	}
}

func TestReadyOrder(t *testing.T) {
	b := owner(t, 2, 5, 3)
	o := b.Origin(1)
	var s [5]lobby.Session
	for i := range s {
		var err error
		s[i], err = o.Claim(lobby.Player(i + 1))
		if err != nil || !b.Step(nil) || !o.Step(take) {
			t.Fatal("claim", i, err)
		}
		checkOrigin(t, o)
	}
	q := lobby.Request{Sequence: 1, Op: lobby.Status}
	var ready []lobby.Session
	due := 0
	arrive := func(s lobby.Session) {
		ready = append(ready, s)
		due = len(ready)
	}
	step := func(take, progress bool, during func()) {
		t.Helper()
		if due == 0 {
			due = len(ready)
		}
		calls := 0
		got := o.Step(func(d lobby.Decision) bool {
			calls++
			if d != (lobby.Decision{Session: ready[0], Sequence: 1, Result: lobby.OK, Decided: true}) {
				t.Fatal("offer", d, "want head of", ready)
			}
			if during != nil {
				during()
			}
			head := ready[0]
			ready = ready[1:]
			due--
			if !take {
				ready = append(ready, head)
			}
			return take
		})
		if calls != 1 || got != progress {
			t.Fatal("step", calls, got)
		}
		var last credit
		if due > 0 {
			last = o.lookup(ready[due-1]).pending
		}
		if o.through != last || o.Runnable() != (due > 0 || o.observed < o.answered.Load()) {
			t.Fatal("remaining turns", ready[:due], "marker", o.through, "want", last)
		}
		checkOrigin(t, o)
	}
	// Arrival order differs from slot order. Stalls rotate the oldest reply.
	for _, i := range []int{4, 0, 2} {
		if o.Submit(s[i], q) != nil || !b.Step(nil) {
			t.Fatal("submit", i)
		}
		arrive(s[i])
		step(false, true, nil)
	}
	for range 2 * len(ready) {
		step(false, false, nil)
	}
	// Withdraw the last turn during its predecessor's offer and reuse its
	// credit before the owner has even processed the retirement.
	step(false, false, func() {
		if due != 2 {
			t.Fatal("expected two turns left", due)
		}
		o.Retire(ready[1])
		if o.through != o.ready {
			t.Fatal("the active offer should now end this pass")
		}
		ready = append(ready[:1], ready[2:]...)
		due--
		if o.Submit(s[1], q) != nil || !b.Step(nil) || !b.Step(nil) {
			t.Fatal("retire and reuse")
		}
		checkOrigin(t, o)
	})
	step(true, true, nil) // Observe the retirement.
	arrive(s[1])
	step(true, true, nil)
	step(true, true, nil)
	if o.Pending() || o.Settled() || len(ready) != 0 {
		t.Fatal("idle grants")
	}
	o.Stop()
	for b.Step(nil) {
		o.Step(take)
	}
	checkOrigin(t, o)
	if !o.Settled() {
		t.Fatal("incomplete shutdown")
	}
}

func TestRetireDuringRefusal(t *testing.T) {
	b := owner(t, 1, 2, 2)
	o := b.Origin(0)
	_, _ = o.Claim(1)
	rival, _ := o.Claim(1)
	if !b.Step(nil) || !b.Step(nil) || !o.Step(take) {
		t.Fatal("claims")
	}
	o.Step(func(d lobby.Decision) bool {
		if d.Session != rival || d.Result != lobby.Conflict {
			t.Fatal(d)
		}
		o.Retire(rival)
		checkOrigin(t, o)
		if _, err := o.Claim(2); err != iox.ErrWouldBlock || b.Step(nil) {
			t.Fatal("reused the borrowed slot or sent a retirement", err)
		}
		return false
	})
	next, err := o.Claim(2)
	if err != nil || next.Slot != rival.Slot || next.Generation != rival.Generation+1 {
		t.Fatal(next, err)
	}
	o.Stop()
	for b.Step(nil) {
		o.Step(take)
	}
	checkOrigin(t, o)
	if !o.Settled() {
		t.Fatal("incomplete shutdown")
	}
}

func TestClaimRetirementAndReuse(t *testing.T) {
	b := owner(t, 2, 1, 1)
	a, c := b.Origin(0), b.Origin(1)
	s, _ := a.Claim(1)
	rival, _ := c.Claim(1)
	c.Retire(rival)
	select {
	case <-b.Ready():
	default:
		t.Fatal("lost wake")
	}
	if !b.Step(nil) || !b.Step(nil) || !b.Step(nil) || b.Step(nil) {
		t.Fatal("request order")
	}
	if !c.Step(take) || c.Settled() || !c.Step(take) || !c.Settled() {
		t.Fatal("owed retirement")
	}
	a.Step(func(d lobby.Decision) bool {
		if d.Result != lobby.OK || d.Session != s {
			t.Fatal(d)
		}
		a.Retire(s)
		if a.Settled() || a.free != 0 {
			t.Fatal("offer was borrowed")
		}
		return false
	})
	if !b.Step(nil) || !a.Step(take) || !a.Settled() {
		t.Fatal("drain")
	}
	next, err := a.Claim(1)
	if err != nil || next == s {
		t.Fatal(next, err)
	}
	a.Retire(s)
	if !b.Step(nil) || !a.Step(take) || a.Settled() {
		t.Fatal("stale retirement")
	}
	a.Stop()
	b.Step(nil)
	a.Step(take)
}

func TestParkedAnswerDoesNotBlockRetirement(t *testing.T) {
	b := owner(t, 1, 2, 2)
	o := b.Origin(0)
	s, _ := o.Claim(1)
	other, _ := o.Claim(2)
	b.Step(nil)
	b.Step(nil)
	refuse := func(d lobby.Decision) bool { return d.Session != s }
	o.Step(refuse)
	o.Step(refuse)
	o.Retire(other)
	b.Step(nil)
	o.Step(refuse)
	if o.lookup(other) != nil || !o.Pending() || o.Step(refuse) {
		t.Fatal("blocked unrelated acknowledgment")
	}
	if !o.Step(take) || o.Pending() {
		t.Fatal("parked result lost")
	}
	o.Stop()
	b.Step(nil)
	o.Step(take)
}

func startAt(o *Origin, n uint64) {
	o.published.Store(n)
	o.answered.Store(n)
	o.observed = n
}

func TestCounterReserve(t *testing.T) {
	b := owner(t, 1, 4, 2)
	o := b.Origin(0)
	// One claim, one command and one retirement. Empty slots cost nothing.
	startAt(o, math.MaxUint64-3)
	o.slots[0].generation = math.MaxUint64 - 3
	s, err := o.Claim(1)
	if err != nil || s.Generation != math.MaxUint64-2 {
		t.Fatal(s, err)
	}
	b.Step(nil)
	o.Step(take)
	if _, err := o.Claim(2); err != ErrExhausted {
		t.Fatal("unfunded claim", err)
	}
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	if published, err := o.Publish(s, q); !published || err != nil {
		t.Fatal("last command", published, err)
	}
	if published, err := o.Publish(s, q); published || err != nil {
		t.Fatal("duplicate at the position limit", published, err)
	}
	if !b.Step(nil) || b.Step(nil) || !o.Step(take) {
		t.Fatal("expected exactly one decision")
	}
	q.Sequence++
	if published, err := o.Publish(s, q); published || err != ErrExhausted {
		t.Fatal("unfunded command", published, err)
	}
	o.Retire(s)
	b.Step(nil)
	o.Step(take)
	if !o.Settled() || o.observed != math.MaxUint64 || o.grants != 0 || o.provisional != 0 {
		t.Fatal("wrapped")
	}
}

func TestRetirementBeforeRefusal(t *testing.T) {
	for _, early := range []bool{false, true} {
		b := owner(t, 1, 2, 2)
		o := b.Origin(0)
		startAt(o, math.MaxUint64-4)
		s, err := o.Claim(1)
		if err != nil || !b.Step(nil) || !o.Step(take) {
			t.Fatal("first claim", err)
		}
		rival, err := o.Claim(1)
		if err != nil || !b.Step(nil) {
			t.Fatal("rival claim", err)
		}
		// The owner has refused the rival, but the origin can still retire it.
		q := lobby.Request{Sequence: 1, Op: lobby.Status}
		if err := o.Submit(s, q); err != iox.ErrWouldBlock {
			t.Fatal("unobserved refusal", err)
		}
		if early {
			o.Retire(rival)
		}
		offered := false
		if !o.Step(func(d lobby.Decision) bool {
			offered = true
			if d.Session != rival || d.Result != lobby.Conflict {
				t.Fatal(d)
			}
			return false
		}) || offered == early {
			t.Fatal("rival delivery", early, offered)
		}
		o.Retire(rival)
		checkOrigin(t, o)
		var want error
		if early {
			want = ErrExhausted
		}
		if err := o.Submit(s, q); err != want {
			t.Fatal("command after refusal", early, err)
		}
		// The remaining publications are the rival retirement or the command,
		// followed by retirement of the original session.
		o.Stop()
		if !b.Step(nil) || !b.Step(nil) || b.Step(nil) || !o.Step(take) || !o.Step(take) ||
			!o.Settled() || o.observed != math.MaxUint64 || o.grants != 0 || o.provisional != 0 {
			t.Fatal("final positions", early, o.observed, o.grants, o.provisional)
		}
	}
}

func TestPartialOffer(t *testing.T) {
	for _, prefix := range []int{0, 1, match.ReplySize - 1, match.ReplySize} {
		b := owner(t, 1, 1, 1)
		o := b.Origin(0)
		s, err := o.Claim(1)
		if err != nil || !b.Step(nil) || !o.Step(take) {
			t.Fatal(err)
		}
		if err = o.Submit(s, lobby.Request{Sequence: 1, Op: lobby.Fill}); err != nil || !b.Step(nil) {
			t.Fatal(err)
		}
		// A binding with partial writes tracks its own suffix while the
		// origin retains the original immutable decision and credit.
		var got, want [match.ReplySize]byte
		offset, calls := 0, 0
		offer := func(d lobby.Decision) bool {
			wire := match.Reply(d)
			calls++
			end := len(wire)
			if calls == 1 {
				want = wire
				end = prefix
			}
			offset += copy(got[offset:], wire[offset:end])
			return offset == len(wire)
		}
		o.Step(offer)
		if o.Pending() != (prefix < len(want)) || b.Step(nil) {
			t.Fatal("early release or duplicate", prefix)
		}
		o.Step(offer)
		if got != want || offset != len(want) || o.Pending() || calls > 2 {
			t.Fatal("corrupt retry", prefix)
		}
		o.Stop()
		if !b.Step(nil) || !o.Step(take) || !o.Settled() {
			t.Fatal("retirement")
		}
	}
}

func TestIndependentLoops(t *testing.T) {
	synctest.Test(t, runIndependentLoops)
}

func runIndependentLoops(t *testing.T) {
	b := owner(t, 2, 2, 2)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for b.Step(nil) {
			}
			select {
			case <-stop:
				return
			case <-b.Ready():
			}
		}
	}()
	defer func() { close(stop); <-done }()
	var loops sync.WaitGroup
	for i := range 2 {
		loops.Go(func() {
			o := b.Origin(i)
			drain := func(want lobby.Decision) bool {
				var got lobby.Decision
				accept := func(d lobby.Decision) bool { got = d; return true }
				for o.Pending() {
					if o.Step(accept) {
						continue
					}
					// The test clock can advance only once the owner is
					// waiting again. It must have answered this ticket.
					time.Sleep(time.Nanosecond)
					if !o.Step(accept) {
						t.Logf("origin %d idle with %d of %d tickets answered", i, o.answered.Load(), o.published.Load())
						return false
					}
				}
				return got == want
			}
			for range 16 {
				s, err := o.Claim(lobby.Player(i + 1))
				if err != nil || !drain(lobby.Decision{Session: s, Result: lobby.OK}) {
					t.Error("claim", i, s, err)
					return
				}
				for seq := uint64(1); seq <= 8; seq++ {
					if err := o.Submit(s, lobby.Request{Sequence: seq, Op: lobby.Status}); err != nil {
						t.Error("submit", s, seq, err)
						return
					}
					want := lobby.Decision{Session: s, Sequence: seq, Result: lobby.OK, Decided: true}
					if seq == 8 {
						o.Retire(s)
						want = lobby.Decision{}
					}
					if !drain(want) || o.Settled() != (seq == 8) {
						t.Error("answer or settlement", s, seq)
						return
					}
				}
			}
			// Both loops can fill their entire ticket interval while
			// the owner is reading the claims or waiting for a hint.
			for j := range 2 {
				if _, err := o.Claim(lobby.Player(3 + 2*i + j)); err != nil {
					t.Error("final claim", i, j, err)
					return
				}
			}
			o.Stop()
			if !drain(lobby.Decision{}) || !o.Settled() {
				t.Error("stop", i)
			}
		})
	}
	loops.Wait()
}
