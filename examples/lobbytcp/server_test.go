// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobbytcp

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
	"code.hybscloud.com/urex/lobby/bridge"
	"code.hybscloud.com/uring"
)

type binding struct {
	conn    urex.Conn
	session lobby.Session
	player  lobby.Player
}

func (h *handler) current(b binding) bool {
	p := h.lookup(b.session)
	return p != nil && p.conn == b.conn && p.player == b.player && h.connection(b.conn) == p
}

func lobbyFixture(t testing.TB, slots, depth int) (*handler, *bridge.Owner) {
	t.Helper()
	l, err := lobby.New(slots, []lobby.Pool{{Rooms: 1, Seats: slots}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := bridge.New(l, 1, slots, depth)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(owner.Origin(0), Access{Permit: func(lobby.Player, lobby.Session) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	h.closeConn = func(c urex.Conn) error { h.FinalizeConn(c); return nil }
	h.send = func(urex.Conn, []byte) error { return nil }
	return h, owner
}

func bindPlayer(t testing.TB, h *handler, owner *bridge.Owner, c urex.Conn, player lobby.Player) binding {
	t.Helper()
	s, err := h.origin.Claim(player)
	if err != nil {
		t.Fatal(err)
	}
	h.bind(c, s, player)
	if !owner.Step(nil) {
		t.Fatal("missing claim response")
	}
	h.advance()
	b := binding{conn: c, session: s, player: player}
	if h.origin.Pending() || !h.current(b) {
		t.Fatal("unsettled claim")
	}
	return b
}

func bindingFixture(t testing.TB) (*handler, *bridge.Owner, binding) {
	t.Helper()
	h, owner := lobbyFixture(t, 1, 1)
	return h, owner, bindPlayer(t, h, owner, 9, 1)
}

func TestInputGrant(t *testing.T) {
	const (
		seq  = "\x00\x00\x00\x00\x00\x00\x00\x01"
		pool = "\x00\x00\x00\x00"
		code = "\x00\x21\x01"
		path = "\x0b/match/fill"
	)
	for _, tc := range []struct {
		name, wire string
		checks     int
	}{
		{"missing pool by code", seq + code, 0},
		{"missing pool by path", seq + path, 0},
		{"zero sequence", pool + pool + code + pool, 0},
		{"unknown code", seq + "\x00\x21\x05" + pool, 0},
		{"unknown path", seq + "\x0b/match/none" + pool, 0},
		{"denied by code", seq + code + pool, 1},
		{"denied by path", seq + path + pool, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, owner, b := bindingFixture(t)
			checks := 0
			h.access.Permit = func(player lobby.Player, session lobby.Session) bool {
				if player != b.player || session != b.session {
					t.Fatal("wrong binding", player, session)
				}
				checks++
				return false
			}
			h.HandleData(context.Background(), b.conn, []byte(tc.wire))
			if checks != tc.checks {
				t.Fatalf("got %d grant checks, want %d", checks, tc.checks)
			}
			if h.current(b) || !owner.Step(nil) || owner.Step(nil) || !h.advance() || !h.origin.Settled() {
				t.Fatal("expected only retirement")
			}
		})
	}
}

func TestReplaceDuringInputGrant(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		h, owner, b := bindingFixture(t)
		var replacement binding
		h.access.Permit = func(lobby.Player, lobby.Session) bool {
			h.FinalizeConn(b.conn)
			if !owner.Step(nil) || !h.advance() || !h.origin.Settled() {
				t.Fatal("old session still charged")
			}
			h.access.Permit = func(lobby.Player, lobby.Session) bool { return true }
			replacement = bindPlayer(t, h, owner, b.conn, b.player)
			return allowed
		}
		request(h, b, lobby.Request{Op: lobby.Fill, Sequence: 1}, true)
		if replacement.session == b.session || !h.current(replacement) || owner.Step(nil) {
			t.Fatal("old input affected replacement", allowed)
		}
	}
}

func TestRetryFrontier(t *testing.T) {
	for _, tc := range []struct {
		name   string
		first  error
		revoke bool
		sends  int
	}{
		{"accepted", nil, false, 1},
		{"submission pressure", iox.ErrWouldBlock, false, 1},
		{"queue full", urex.ErrSendQueueFull, false, 2},
		{"revoked", urex.ErrSendQueueFull, true, 1},
		{"failed", errors.New("failure"), false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, owner, b := bindingFixture(t)
			sends := 0
			var first [1 + match.ReplySize]byte
			h.send = func(c urex.Conn, frame []byte) error {
				sends++
				if c != b.conn || int(frame[0]) != match.ReplySize {
					t.Fatal("record")
				}
				if sends == 1 {
					copy(first[:], frame)
					return tc.first
				}
				if first != [1 + match.ReplySize]byte(frame) {
					t.Fatal("changed retry")
				}
				return nil
			}
			var dst [match.MaxRequest]byte
			q := lobby.Request{Op: lobby.Fill, Sequence: 1}
			n := match.Encode(&dst, q, true)
			h.HandleData(context.Background(), b.conn, dst[:n])
			changes := 0
			if !owner.Step(func(lobby.Change) { changes++ }) || changes != 1 {
				t.Fatal("decision")
			}
			h.step(time.Now(), false)
			if tc.first == urex.ErrSendQueueFull {
				// Retry by code while the path's decision still owns the only
				// reply credit. Recheck the grant without publishing again.
				checks := 0
				h.access.Permit = func(lobby.Player, lobby.Session) bool { checks++; return true }
				n = match.Encode(&dst, q, false)
				h.HandleData(context.Background(), b.conn, dst[:n])
				if checks != 1 || !h.current(b) || !h.origin.Pending() || owner.Step(nil) {
					t.Fatal("retry did not share the pending decision")
				}
			}
			if tc.revoke {
				h.access.Permit = func(lobby.Player, lobby.Session) bool { return false }
			}
			h.HandleWritten(context.Background(), b.conn, 1)
			h.step(time.Now(), false)
			if sends != tc.sends {
				t.Fatal(sends)
			}
			if tc.revoke && h.current(b) {
				t.Fatal("grant not checked again")
			}
			h.FinalizeConn(b.conn)
			if !owner.Step(func(lobby.Change) { changes++ }) || changes != 2 || owner.Step(nil) {
				t.Fatal("duplicate or lost change")
			}
			if !h.step(time.Now(), true).Retired {
				t.Fatal("late retirement")
			}
		})
	}
}

func answeredClaims(t *testing.T, n int) *handler {
	t.Helper()
	h, owner := lobbyFixture(t, n, n)
	for i := 1; i <= n; i++ {
		s, err := h.origin.Claim(lobby.Player(i))
		if err != nil || !owner.Step(nil) {
			t.Fatal("claim", i, err)
		}
		h.bind(urex.Conn(i), s, lobby.Player(i))
	}
	t.Cleanup(func() {
		h.origin.Stop()
		for owner.Step(nil) {
		}
		for i := range n {
			want := urex.DriverState{Ready: i+1 < n, Retired: i+1 == n}
			if got := h.step(time.Now(), true); got != want {
				t.Fatal("drain", i, got, want)
			}
		}
	})
	return h
}

func TestDriverWakesOnlyTheWritableConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := answeredClaims(t, 3)
		writable := urex.Conn(3)
		var sent urex.Conn
		h.send = func(c urex.Conn, _ []byte) error {
			if sent != 0 {
				t.Fatal("multiple offers in one step")
			}
			sent = c
			if c == writable {
				return nil
			}
			return urex.ErrSendQueueFull
		}
		deadline := time.Now().Add(recheck)
		step := func(want urex.Conn, ready bool) {
			t.Helper()
			sent = 0
			state := h.step(time.Now(), false)
			expected := urex.DriverState{Ready: ready}
			if !ready {
				expected.Deadline = deadline
			}
			if sent != want || state != expected {
				t.Fatal("offer", sent, state, "want", want, expected)
			}
		}
		// Clients 1 and 2 stall. Neither delays the next answer.
		step(1, true)
		step(2, true)
		step(3, false)

		time.Sleep(recheck / 2)
		h.HandleWritten(context.Background(), 3, 1)
		if h.wake || h.origin.Runnable() {
			t.Fatal("unrelated capacity woke stalled clients")
		}
		h.HandleWritten(context.Background(), 2, 1)
		if !h.wake {
			t.Fatal("lost capacity notification")
		}
		step(2, false) // Still full. The original deadline must survive.
		step(0, false)
		time.Sleep(time.Until(deadline))
		deadline = time.Now().Add(recheck)
		step(1, true)
		writable = 2
		step(2, false)
		time.Sleep(time.Until(deadline))
		deadline = time.Now().Add(recheck)
		step(1, false)
	})
}

// Expire the timer before each turn or during the last one. After expiry
// every offer takes longer than the interval and every queue stays full.
func TestDriverWaitsAfterSlowRefusals(t *testing.T) {
	for _, n := range []int{1, 2, 5} {
		for before := range n + 1 {
			synctest.Test(t, func(t *testing.T) {
				h := answeredClaims(t, n)
				var cost time.Duration
				var calls int
				h.send = func(c urex.Conn, _ []byte) error {
					if c != urex.Conn(calls%n+1) {
						t.Fatal("out of order", n, before, calls, c)
					}
					calls++
					time.Sleep(cost)
					return urex.ErrSendQueueFull
				}
				for range n {
					h.step(time.Now(), false)
				}
				due := time.Now().Add(recheck)
				if before > 0 {
					for i := range n {
						h.HandleWritten(context.Background(), urex.Conn(i+1), 1)
					}
				}
				for i := range before {
					want := urex.DriverState{Ready: true}
					if i+1 == n {
						// Keep the old deadline even when it falls inside the offer.
						cost = recheck + time.Microsecond
						want = urex.DriverState{Deadline: due}
					}
					if got := h.step(time.Now(), false); got != want || h.wake {
						t.Fatal("before expiry", n, before, i, got, want)
					}
				}
				time.Sleep(time.Until(due))
				cost = recheck + time.Microsecond
				for i := range n {
					got := h.step(time.Now(), false)
					want := urex.DriverState{Ready: true}
					if i == n-1 {
						want = urex.DriverState{Deadline: time.Now().Add(recheck)}
					}
					if got != want || calls != n+before+i+1 {
						t.Fatal("slow pass", n, before, i, calls, got, want)
					}
				}
			})
		}
	}
}

func TestDriverRearmsDuringRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, hint := range []bool{false, true} {
			h := answeredClaims(t, 3)
			var sent, writable urex.Conn
			h.send = func(c urex.Conn, _ []byte) error {
				sent = c
				if c == writable {
					return nil
				}
				return urex.ErrSendQueueFull
			}
			for range 3 {
				h.step(time.Now(), false)
			}
			step := func(want urex.Conn, ready bool) {
				t.Helper()
				sent = 0
				if state := h.step(time.Now(), false); sent != want || state.Ready != ready {
					t.Fatal("hint", hint, "sent", sent, "want", want, state)
				}
			}
			time.Sleep(recheck)
			step(1, true)
			// Either the hint for 1 or a successful offer to 2 starts the
			// timer again while 3 is still due its first retry.
			if hint {
				h.HandleWritten(context.Background(), 1, 1)
			} else {
				writable = 2
			}
			time.Sleep(recheck / 2)
			step(2, true)
			time.Sleep(recheck)
			step(3, true)
			step(1, hint)
			if hint {
				step(2, false)
			}
		}
	})
}

func TestReplaceDuringOffer(t *testing.T) {
	for _, cut := range []string{"grant", "revoke", "sent", "accepted", "closed"} {
		t.Run(cut, func(t *testing.T) {
			h, owner, b := bindingFixture(t)
			replacement := b
			replacement.session.Generation++
			// Force even the cell and descriptor to match. The real bridge
			// keeps the slot charged until this offer returns.
			replace := func() {
				h.FinalizeConn(b.conn)
				h.bind(b.conn, replacement.session, replacement.player)
			}
			h.access.Permit = func(lobby.Player, lobby.Session) bool {
				if cut == "grant" || cut == "revoke" {
					replace()
				}
				return cut != "revoke"
			}
			h.send = func(urex.Conn, []byte) error {
				replace()
				switch cut {
				case "sent":
					return nil
				case "accepted":
					return iox.ErrWouldBlock
				case "closed":
					return urex.ErrClosed
				default:
					t.Fatal("sent across replacement")
					return nil
				}
			}
			if err := h.origin.Submit(b.session, lobby.Request{Op: lobby.Status, Sequence: 1}); err != nil {
				t.Fatal(err)
			}
			owner.Step(nil)
			h.step(time.Now(), false)
			if !h.current(replacement) || h.connection(b.conn).sent != 0 || h.lookup(b.session) != nil {
				t.Fatal("old offer affected replacement")
			}
			if d := h.step(time.Now(), true); d.Retired || d.Ready || d.Deadline.IsZero() {
				t.Fatal(d)
			}
			owner.Step(nil)
			if !h.step(time.Now(), true).Retired {
				t.Fatal("not drained")
			}
		})
	}
}

func TestOfferAllocs(t *testing.T) {
	h, owner, b := bindingFixture(t)
	q := lobby.Request{Op: lobby.Status}
	if n := testing.AllocsPerRun(100, func() {
		q.Sequence++
		if !h.admit(h.connection(b.conn), q) || !owner.Step(nil) {
			t.Fatal("missing request")
		}
		h.advance()
		if h.origin.Pending() {
			t.Fatal("unsettled offer")
		}
	}); n != 0 {
		t.Fatal(n)
	}
}

func TestFramedRequests(t *testing.T) {
	h, owner, b := bindingFixture(t)
	checks := 0
	h.access.Permit = func(lobby.Player, lobby.Session) bool { checks++; return true }
	ctx := context.Background()
	graph := urex.FramerMiddleware()(h)
	var body [match.MaxRequest]byte
	request := lobby.Request{Op: lobby.Fill, Sequence: 1}
	var input []byte
	for _, path := range []bool{false, true} {
		n := match.Encode(&body, request, path)
		input = append(input, byte(n))
		input = append(input, body[:n]...)
	}
	graph.HandleData(ctx, b.conn, input[:3])
	if checks != 0 || owner.Step(nil) {
		t.Fatal("observed a prefix")
	}
	graph.HandleData(ctx, b.conn, input[3:])
	if checks != 2 || !owner.Step(nil) || owner.Step(nil) {
		t.Fatal("expected two grant checks and one publication")
	}
	h.step(time.Now(), false)

	// Both retries and the next command can arrive in one TCP read.
	n := match.Encode(&body, lobby.Request{Op: lobby.Status, Sequence: 2}, true)
	batch := append(input, byte(n))
	batch = append(batch, body[:n]...)
	var replies []lobby.Decision
	h.send = func(_ urex.Conn, frame []byte) error {
		d, ok := match.ReadReply(frame[1:])
		if !ok {
			t.Fatal("invalid reply")
		}
		replies = append(replies, d)
		return nil
	}
	graph.HandleData(ctx, b.conn, batch)
	for range 2 {
		if !owner.Step(nil) || owner.Step(nil) {
			t.Fatal("expected one exchange per turn")
		}
		h.advance()
	}
	if len(replies) != 1 || replies[0].Sequence != 2 || !replies[0].Decided ||
		replies[0].Membership.Session != b.session || h.origin.Pending() {
		t.Fatal("missing status or extra reply", replies)
	}

	h.access.Permit = func(lobby.Player, lobby.Session) bool { return false }
	graph.HandleData(ctx, b.conn, input)
	if h.current(b) || !owner.Step(nil) || owner.Step(nil) || !h.step(time.Now(), true).Retired {
		t.Fatal("denied command or repeated retirement")
	}
	h.bind(b.conn, b.session, b.player)
	h.HandleAccept(ctx, b.conn, 0)
	if h.current(b) {
		t.Fatal("accepted without credentials")
	}
}

func nativeFixture(t *testing.T) (*Server, *bridge.Owner) {
	t.Helper()
	l, err := lobby.New(1, []lobby.Pool{{Rooms: 1, Seats: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bridge.New(l, 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	opts := urex.DefaultRuntimeOptions()
	opts.MaxConnections, opts.MaxPendingSends, opts.MaxPendingSendBytes = 1, 1, 128
	opts.Options = append(opts.Options, func(o *uring.Options) {
		o.Entries, o.ReadBufferNum, o.LockedBufferMem = uring.EntriesNano, uring.EntriesNano, uring.BufferSizeLarge
	})
	s, err := New(b.Origin(0), Access{
		Identify: func(urex.ConnContext) lobby.Player { return 1 },
		Permit:   func(lobby.Player, lobby.Session) bool { return true },
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	return s, b
}

func TestNativeShutdownDuringHandoff(t *testing.T) {
	s, owner := nativeFixture(t)
	h := s.h
	// Drive the real Poll boundary. Keep the owner paused during the
	// callback so we can count exactly what reached it after shutdown.
	h.send = func(urex.Conn, []byte) error { return nil }
	h.closeConn = func(c urex.Conn) error { h.FinalizeConn(c); return nil }
	if err := s.rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	b := bindPlayer(t, h, owner, 9, 1)
	status := lobby.Request{Sequence: 1, Op: lobby.Status}
	request(h, b, status, false)
	if !owner.Step(nil) {
		t.Fatal("missing status")
	}
	h.advance()
	request(h, b, status, true)
	request(h, b, lobby.Request{Sequence: 2, Op: lobby.Fill}, false)
	if h.connection(b.conn).held == 0 || !owner.Step(nil) {
		t.Fatal("missing retry or successor")
	}
	var nested error
	h.access.Permit = func(lobby.Player, lobby.Session) bool {
		nested = s.Shutdown()
		return true
	}
	pollErr := s.Poll()
	turns, changes := 0, 0
	for owner.Step(func(lobby.Change) { changes++ }) {
		turns++
	}
	err := s.Shutdown()
	if !iox.IsWouldBlock(nested) || pollErr != nil || err != nil {
		t.Fatal("shutdown", nested, pollErr, err)
	}
	if turns != 1 || changes != 0 || !h.origin.Settled() || h.free != 1 || h.current(b) {
		t.Fatal("expected retirement alone", turns, changes)
	}
}

func TestNativeReplyAdmission(t *testing.T) {
	s, b := nativeFixture(t)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			for b.Step(nil) {
			}
			select {
			case <-b.Ready():
			case <-stop:
				return
			}
		}
	}()
	defer func() {
		s.Seal()
		err := s.Shutdown()
		if errors.Is(err, urex.ErrDrainTimeout) {
			err = s.Shutdown()
		}
		close(stop)
		<-done
		if err != nil || s.Pending() || !b.Origin(0).Settled() {
			t.Error("shutdown", err)
		}
	}()
	addr, err := s.Start(context.Background(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	// Occupy the only record with an empty frame. Then remove every spare
	// submission context on each retry, returning them before the next poll.
	refusals, accepted := 0, 0
	s.h.send = func(c urex.Conn, frame []byte) error {
		if refusals == 0 {
			if err := s.rt.Send(c, []byte{0}); err != nil && !iox.IsWouldBlock(err) {
				return err
			}
		}
		ring := s.rt.Ring()
		for x := ring.ExtSQE(); x != nil; x = ring.ExtSQE() {
			defer ring.PutExtSQE(x)
		}
		err := s.rt.Send(c, frame)
		switch {
		case err == urex.ErrSendQueueFull:
			refusals++
		case iox.IsWouldBlock(err):
			accepted++
		default:
			t.Errorf("unexpected send result %v", err)
		}
		return err
	}
	c, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	deadline := time.Now().Add(3 * time.Second)
	if err := c.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	var wire [2 + match.ReplySize]byte
	go func() { _, err := io.ReadFull(c, wire[:]); read <- err }()
	for time.Now().Before(deadline) {
		if err := s.Poll(); err != nil && !iox.IsWouldBlock(err) {
			t.Fatal(err)
		}
		select {
		case err := <-read:
			d, ok := match.ReadReply(wire[2:])
			if err != nil || wire[0] != 0 || wire[1] != match.ReplySize || !ok || d.Sequence != 0 || d.Result != lobby.OK ||
				refusals == 0 || accepted != 1 || s.Pending() {
				t.Fatal(err, d, refusals, accepted)
			}
			return
		default:
			time.Sleep(20 * time.Microsecond)
		}
	}
	t.Fatal("claim did not reach the peer", refusals, accepted)
}
