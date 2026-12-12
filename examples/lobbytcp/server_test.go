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
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
	"code.hybscloud.com/urex/lobby/bridge"
	"code.hybscloud.com/uring"
)

func bindingFixture(t testing.TB) (*handler, *bridge.Owner, binding) {
	t.Helper()
	l, err := lobby.New(1, []lobby.Pool{{Rooms: 1, Seats: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := bridge.New(l, 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	p, err := match.New()
	if err != nil {
		t.Fatal(err)
	}
	o := owner.Origin(0)
	s, err := o.Claim(1)
	if err != nil {
		t.Fatal(err)
	}
	b := binding{conn: 9, session: s, player: 1}
	h := &handler{origin: o, protocol: p, byConn: map[urex.Conn]binding{9: b}, bySession: map[lobby.Session]binding{s: b},
		access: Access{Permit: func(lobby.Player, lobby.Session) bool { return true }}}
	h.closeConn = func(c urex.Conn) error { h.FinalizeConn(c); return nil }
	h.send = func(urex.Conn, []byte) error { return nil }
	if !owner.Step(nil) || !o.Step(h.offer) {
		t.Fatal("missing claim response")
	}
	return h, owner, b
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
			n := match.Encode(&dst, lobby.Request{Op: lobby.Fill, Sequence: 1}, true)
			h.HandleData(context.Background(), b.conn, dst[:n])
			changes := 0
			if !owner.Step(func(lobby.Change) { changes++ }) || changes != 1 {
				t.Fatal("decision")
			}
			h.step(time.Now(), false)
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

func TestDriverFinishesOfferPass(t *testing.T) {
	l, err := lobby.New(3, []lobby.Pool{{Rooms: 1, Seats: 3}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := bridge.New(l, 1, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	h := &handler{
		origin:    owner.Origin(0),
		byConn:    make(map[urex.Conn]binding),
		bySession: make(map[lobby.Session]binding),
		access:    Access{Permit: func(lobby.Player, lobby.Session) bool { return true }},
	}
	for i := 1; i <= 3; i++ {
		b := binding{conn: urex.Conn(i), player: lobby.Player(i)}
		b.session, err = h.origin.Claim(b.player)
		if err != nil || !owner.Step(nil) {
			t.Fatal("claim", i, err)
		}
		h.byConn[b.conn], h.bySession[b.session] = b, b
	}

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
	now := time.Now()
	step := func(want urex.Conn, ready bool) {
		t.Helper()
		sent = 0
		state := h.step(now, false)
		expected := urex.DriverState{Ready: ready}
		if !ready {
			expected.Deadline = now.Add(recheck)
		}
		if sent != want || state != expected {
			t.Fatal("offer", sent, state, "want", want, expected)
		}
	}
	// The fourth offer stalls without an incoming return. Client 3 still
	// needs its first turn before the driver may wait.
	step(1, true)
	step(1, true)
	step(2, true)
	step(1, true)
	step(3, false)

	now = now.Add(recheck)
	step(2, true)
	writable = 2
	h.HandleWritten(context.Background(), 2, 1)
	if !h.wake {
		t.Fatal("lost capacity notification")
	}
	step(1, true)
	step(2, false)
	now = now.Add(recheck)
	step(1, false)

	h.origin.Stop()
	for owner.Step(nil) {
	}
	for i := range 3 {
		if got := h.step(now, true); got != (urex.DriverState{Ready: i < 2, Retired: i == 2}) {
			t.Fatal("drain", i, got)
		}
	}
}

func TestCloseDuringSend(t *testing.T) {
	h, owner, b := bindingFixture(t)
	replacement := b
	replacement.session.Generation++
	h.send = func(c urex.Conn, _ []byte) error {
		h.FinalizeConn(c)
		h.byConn[c] = replacement
		return urex.ErrClosed
	}
	if err := h.origin.Submit(b.session, lobby.Request{Op: lobby.Status, Sequence: 1}); err != nil {
		t.Fatal(err)
	}
	owner.Step(nil)
	h.step(time.Now(), false)
	if !h.current(replacement) {
		t.Fatal("closed replacement")
	}
	if d := h.step(time.Now(), true); d.Retired || d.Ready || d.Deadline.IsZero() {
		t.Fatal(d)
	}
	owner.Step(nil)
	if !h.step(time.Now(), true).Retired {
		t.Fatal("not drained")
	}
}

func TestOfferAllocs(t *testing.T) {
	h, _, b := bindingFixture(t)
	d := lobby.Decision{Session: b.session, Sequence: 1, Decided: true, Result: lobby.OK}
	if n := testing.AllocsPerRun(100, func() { h.offer(d) }); n != 0 {
		t.Fatal(n)
	}
}

func TestFramedRequests(t *testing.T) {
	h, owner, b := bindingFixture(t)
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
	if owner.Step(nil) {
		t.Fatal("published a prefix")
	}
	graph.HandleData(ctx, b.conn, input[3:])
	if !owner.Step(nil) || owner.Step(nil) {
		t.Fatal("aliases did not coalesce")
	}
	h.step(time.Now(), false)
	h.access.Permit = func(lobby.Player, lobby.Session) bool { return false }
	graph.HandleData(ctx, b.conn, input)
	if h.current(b) || !owner.Step(nil) || owner.Step(nil) || !h.step(time.Now(), true).Retired {
		t.Fatal("denied command or repeated retirement")
	}
	h.byConn[b.conn] = b
	h.HandleAccept(ctx, b.conn, 0)
	if h.current(b) {
		t.Fatal("accepted without credentials")
	}
}

func TestNativeReplyAdmission(t *testing.T) {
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
