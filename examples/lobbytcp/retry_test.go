// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobbytcp

import (
	"context"
	"math"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
)

func request(h *handler, b binding, q lobby.Request, path bool) {
	var input [match.MaxRequest]byte
	n := match.Encode(&input, q, path)
	h.HandleData(context.Background(), b.conn, input[:n])
	clear(input[:])
}

func TestPendingCopyPreservesRetrySchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, owner := lobbyFixture(t, 2, 2)
		a := bindPlayer(t, h, owner, 1, 1)
		b := bindPlayer(t, h, owner, 2, 2)
		var offers []urex.Conn
		h.send = func(c urex.Conn, _ []byte) error {
			offers = append(offers, c)
			if len(offers) == 4 {
				time.Sleep(recheck + time.Microsecond)
			}
			return urex.ErrSendQueueFull
		}
		q := lobby.Request{Op: lobby.Status, Sequence: 1}
		due := time.Now().Add(recheck)
		for _, p := range []binding{a, b} {
			request(h, p, q, false)
			request(h, p, q, true)
			if !h.wake || !owner.Step(nil) || owner.Step(nil) {
				t.Fatal("expected one publication and a pending wake")
			}
			if got := h.step(time.Now(), false); got != (urex.DriverState{Deadline: due}) {
				t.Fatal("first refusal", got)
			}
		}

		// A copy at expiry must not start the next interval before B's
		// slow refusal. Otherwise every pass can end with an overdue timer.
		time.Sleep(recheck)
		request(h, a, q, true)
		if got := h.step(time.Now(), false); got != (urex.DriverState{Ready: true}) {
			t.Fatal("first retry", got)
		}
		got := h.step(time.Now(), false)
		if got != (urex.DriverState{Deadline: time.Now().Add(recheck)}) ||
			len(offers) != 4 || offers[2] != a.conn || offers[3] != b.conn {
			t.Fatal("retry pass", offers, got)
		}
		request(h, b, q, true)
		if h.wake || h.origin.Runnable() || owner.Step(nil) {
			t.Fatal("copy woke an idle loop")
		}
		h.access.Permit = func(lobby.Player, lobby.Session) bool { return false }
		request(h, b, q, false)
		if h.current(b) || !h.wake {
			t.Fatal("copy bypassed revocation")
		}
		h.FinalizeConn(a.conn)
		for range 2 {
			owner.Step(nil)
			h.step(time.Now(), true)
		}
		if !h.origin.Settled() {
			t.Fatal("pending retirements")
		}
	})
}

// The client retries before seeing the first reply, then sees it and
// immediately leaves. There is only one exchange in the entire bridge.
func TestReplyCrossesRetry(t *testing.T) {
	for _, cut := range []string{"published", "answered", "parked", "transferred"} {
		t.Run(cut, func(t *testing.T) {
			h, owner, b := bindingFixture(t)
			var replies []lobby.Decision
			h.send = func(_ urex.Conn, frame []byte) error {
				d, ok := match.ReadReply(frame[1:])
				if !ok {
					t.Fatal("invalid reply")
				}
				if len(replies) == 1 && cut == "parked" && d.Sequence == 1 {
					return urex.ErrSendQueueFull
				}
				replies = append(replies, d)
				return iox.ErrWouldBlock // The runtime accepted its copy.
			}
			var changes []lobby.Change
			decide := func() {
				t.Helper()
				if !owner.Step(func(x lobby.Change) { changes = append(changes, x) }) || owner.Step(nil) {
					t.Fatal("expected exactly one owner turn")
				}
			}
			fill := lobby.Request{Sequence: 1, Op: lobby.Fill}
			request(h, b, fill, false)
			decide()
			h.advance()
			if len(replies) != 1 || len(changes) != 1 {
				t.Fatal(replies, changes)
			}
			request(h, b, fill, true)
			if cut != "published" {
				decide()
			}
			if cut == "parked" || cut == "transferred" {
				h.advance()
			}
			seat := replies[0].Membership
			leave := lobby.Request{Sequence: 2, Op: lobby.Leave, Seat: seat}
			request(h, b, leave, true)
			if cut == "published" {
				h.step(time.Now(), false) // Consume the wake while the owner is paused.
			}
			request(h, b, leave, false)
			if cut == "published" && h.wake {
				t.Fatal("held copy woke the driver")
			}
			s := Server{h: h}
			s.Seal()
			if !s.Pending() || !h.current(b) {
				t.Fatal("successor lost its binding")
			}
			if cut == "published" {
				decide()
			}
			if cut != "transferred" {
				if !h.origin.Runnable() {
					t.Fatal("waiting for output despite the successor")
				}
				h.advance()
			}
			decide()
			h.advance()
			if !h.current(b) || s.Pending() || h.free != 1 || h.waiting[0] != (successor{}) || len(changes) != 2 ||
				changes[0] != (lobby.Change{Player: b.player, After: seat}) ||
				changes[1] != (lobby.Change{Player: b.player, Before: seat}) {
				t.Fatal("wrong membership history", changes)
			}
			if cut == "transferred" {
				if len(replies) != 3 || replies[1] != replies[0] {
					t.Fatal("lost or changed an accepted copy", replies)
				}
			} else if len(replies) != 2 {
				t.Fatal("sent a superseded reply", replies)
			}
			waiting := match.Pending{Session: b.session, Request: leave}
			for _, d := range replies[1:] {
				waiting = waiting.Step(d)
			}
			if waiting.Observe() != (lobby.Decision{Session: b.session, Sequence: 2, Result: lobby.OK, Decided: true}) {
				t.Fatal(waiting)
			}
		})
	}
}

func TestOnlyConfirmedReplayCanYield(t *testing.T) {
	for _, cut := range []string{"first blocked", "changed retry", "gap", "changed successor", "revoked", "retired", "retired in permit"} {
		t.Run(cut, func(t *testing.T) {
			h, owner, b := bindingFixture(t)
			var sends, changes int
			h.send = func(urex.Conn, []byte) error {
				sends++
				if cut == "first blocked" {
					return urex.ErrSendQueueFull
				}
				return nil
			}
			record := func(lobby.Change) { changes++ }
			fill := lobby.Request{Sequence: 1, Op: lobby.Fill}
			request(h, b, fill, true)
			if !owner.Step(record) || changes != 1 {
				t.Fatal("no initial decision")
			}
			h.advance()
			if cut == "changed retry" {
				fill.Pool++
			}
			request(h, b, fill, false)
			next := lobby.Request{Sequence: 2, Op: lobby.Status}
			if cut == "gap" {
				next.Sequence++
			}
			request(h, b, next, true)
			switch cut {
			case "changed successor":
				next.Op = lobby.Fill
				request(h, b, next, false)
			case "revoked", "retired in permit":
				h.access.Permit = func(lobby.Player, lobby.Session) bool {
					if !h.origin.Pending() {
						t.Fatal("handoff looked idle")
					}
					if cut == "revoked" {
						return false
					}
					h.FinalizeConn(b.conn)
					return true
				}
			case "retired":
				h.FinalizeConn(b.conn)
			}
			// At most one replay and one retirement. Neither permits a
			// fresh decision, even if the client sent a valid successor.
			for range 2 {
				owner.Step(record)
				h.advance()
			}
			if h.current(b) || sends != 1 || changes != 2 || owner.Step(nil) || !h.origin.Settled() {
				t.Fatal("bad settlement", sends, changes, h.origin.Pending())
			}
			if h.free != 1 || h.waiting[0] != (successor{}) {
				t.Fatal("successor storage lost or returned twice")
			}
		})
	}
}

func TestSuccessorEncoding(t *testing.T) {
	if n := unsafe.Sizeof(successor{}); n != 40 {
		t.Fatal("bytes per wait", n)
	}
	room := lobby.Room{Pool: math.MaxUint32, Slot: 2, Generation: math.MaxUint64}
	seat := lobby.Membership{
		Session: lobby.Session{Slot: 3, Generation: 4},
		Room:    room, Seat: math.MaxUint32, Generation: 1,
	}
	commands := [...]lobby.Request{
		{Sequence: math.MaxUint64, Op: lobby.Status},
		{Sequence: math.MaxUint64, Op: lobby.Fill},
		{Sequence: math.MaxUint64, Op: lobby.Fill, Pool: math.MaxUint32},
		{Sequence: math.MaxUint64, Op: lobby.Join, Target: room},
		{Sequence: math.MaxUint64, Op: lobby.Leave, Seat: seat},
	}
	p := delivery{sent: math.MaxUint64 - 1, held: 1}
	for _, q := range commands {
		h := handler{waiting: []successor{packSuccessor(&q)}}
		if got := h.waiting[0].request(p.sent + 1); !q.Valid() || got != q {
			t.Fatalf("got %v, want %v", got, q)
		}
		for _, other := range commands {
			if h.admit(&p, other) != (q == other) {
				t.Fatalf("held %v, received %v", q, other)
			}
		}
		q.Sequence--
		if h.admit(&p, q) {
			t.Fatal("accepted the right arguments at the wrong sequence")
		}
	}
}

func TestSuccessorsShareDepth(t *testing.T) {
	// Each pair gets the same refusal. Only an exact retry distinguishes
	// which pool, room or foreign session the client actually supplied.
	t.Run("fill", func(t *testing.T) {
		checkWaitingRetries(t, func(i uint32) lobby.Request {
			return lobby.Request{Op: lobby.Fill, Pool: i}
		})
	})
	t.Run("join", func(t *testing.T) {
		checkWaitingRetries(t, func(i uint32) lobby.Request {
			return lobby.Request{Op: lobby.Join, Target: lobby.Room{Slot: i, Generation: 1}}
		})
	})
	t.Run("leave", func(t *testing.T) {
		checkWaitingRetries(t, func(i uint32) lobby.Request {
			return lobby.Request{Op: lobby.Leave, Seat: lobby.Membership{
				Session: lobby.Session{Slot: math.MaxUint32, Generation: math.MaxUint64 - uint64(i)},
				Room:    lobby.Room{Generation: 1}, Generation: math.MaxUint64,
			}}
		})
	})
}

func checkWaitingRetries(t *testing.T, command func(uint32) lobby.Request) {
	h, owner := lobbyFixture(t, 64, 2)
	if len(h.waiting) != 2 {
		t.Fatal("waiting cells", len(h.waiting))
	}
	a := bindPlayer(t, h, owner, 1, 1)
	b := bindPlayer(t, h, owner, 2, 2)
	c := bindPlayer(t, h, owner, 3, 3)
	first := lobby.Request{Sequence: 1, Op: lobby.Status}
	step := func() {
		t.Helper()
		if !owner.Step(nil) {
			t.Fatal("missing owner turn")
		}
		h.advance()
	}
	for _, p := range []binding{a, b, c} {
		request(h, p, first, false)
		step()
	}
	hold := func(p binding, i uint32) lobby.Request {
		q := command(i)
		q.Sequence = 2
		request(h, p, first, true)
		request(h, p, q, false)
		request(h, p, q, true)
		return q
	}
	hold(a, 1)
	second := hold(b, 2)
	id := h.connection(a.conn).held
	if id == 0 || id == h.connection(b.conn).held || h.free != 0 {
		t.Fatal("did not reach full depth")
	}
	h.FinalizeConn(a.conn)
	step() // Discard A's answer. Its retirement still awaits acknowledgment.
	third := hold(c, 3)
	if h.connection(c.conn).held != id || h.free != 0 {
		t.Fatal("did not reuse the withdrawn wait")
	}
	for range 5 { // B replay, A retirement, C replay, B successor, C successor.
		step()
	}
	if h.origin.Pending() || owner.Step(nil) {
		t.Fatal("extra work")
	}
	var got lobby.Decision
	h.send = func(_ urex.Conn, frame []byte) error {
		got, _ = match.ReadReply(frame[1:])
		return nil
	}
	for _, p := range []binding{b, c} {
		for _, q := range []lobby.Request{second, third} {
			got = lobby.Decision{}
			request(h, p, q, true)
			step()
			want := lobby.Decision{Session: p.session, Sequence: 2, Result: lobby.Mismatch}
			if p == b && q == second || p == c && q == third {
				want.Result, want.Decided = lobby.Unavailable, true
			}
			if got != want {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
		h.FinalizeConn(p.conn)
		step()
	}
	if !h.origin.Settled() {
		t.Fatal("sessions still charged")
	}
	// A foreign session slot must never survive as a free link.
	id = h.free
	for range h.waiting {
		if id == 0 || int(id) > len(h.waiting) {
			t.Fatal("broken waiting list", id)
		}
		id = h.waiting[id-1].slot
	}
	if id != 0 {
		t.Fatal("cycle in waiting list", id)
	}
}

func TestSealDuringAdmission(t *testing.T) {
	h, owner, b := bindingFixture(t)
	s := Server{h: h}
	h.access.Permit = func(lobby.Player, lobby.Session) bool { s.Seal(); return true }
	request(h, b, lobby.Request{Sequence: 1, Op: lobby.Fill}, true)
	if s.Pending() || owner.Step(nil) || !h.current(b) {
		t.Fatal("command admitted across seal")
	}
}

func TestSealDuringIdentification(t *testing.T) {
	h, owner, b := bindingFixture(t)
	h.FinalizeConn(b.conn)
	owner.Step(nil)
	h.advance()
	s := Server{h: h}
	h.access.Identify = func(urex.ConnContext) lobby.Player { s.Seal(); return b.player }
	urex.WithConnContext(urex.NewConnContextMap())(h).HandleAccept(context.Background(), b.conn, 1)
	if !h.sealed || s.Pending() || owner.Step(nil) || len(h.byConn) != 0 {
		t.Fatal("claim admitted across seal")
	}
}

func TestReplyCrossingAllocations(t *testing.T) {
	h, owner, b := bindingFixture(t)
	// Even the refusal of a nonexistent pool is a decision.
	q := lobby.Request{Sequence: 1, Op: lobby.Fill, Pool: 1}
	var answer lobby.Decision
	h.send = func(_ urex.Conn, data []byte) error {
		answer, _ = match.ReadReply(data[1:])
		return nil
	}
	request(h, b, q, true)
	owner.Step(nil)
	h.advance()
	if n := testing.AllocsPerRun(100, func() {
		request(h, b, q, false)
		q.Sequence++
		request(h, b, q, true)
		owner.Step(nil)
		h.advance()
		owner.Step(nil)
		h.advance()
		if !answer.Decided || answer.Sequence != q.Sequence || answer.Result != lobby.Unavailable {
			t.Fatal(answer)
		}
	}); n != 0 {
		t.Fatal(n)
	}
}
