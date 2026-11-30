// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/uring"
)

func TestAssemblyEndAfterEOFReturnsQueuedOwnership(t *testing.T) {
	notices := 0
	f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 3,
		OnEnd: func(_ Endpoint, d Direction) {
			if d == Input {
				notices++
			}
		}})
	c := &f.conns[e.slot]
	q, _ := f.Inbox(e)
	feedAssembly(t, f, e, []byte{1, 'a', 1, 'b'}, 4)
	held, err := q.Take()
	if err != nil {
		t.Fatal(err)
	}
	f.receive(context.Background(), c, &uring.CQEView{})
	if !c.inputEnd || c.inboxLength != 1 || notices != 0 {
		t.Fatal("expected EOF with queued input and deferred notification")
	}
	for range 2 {
		if err := f.End(e, Input); err != nil {
			t.Fatal(err)
		}
	}
	if c.inboxLength != 0 || c.outstanding != 1 || notices != 1 {
		t.Fatal("End(Input) retained queued ownership after EOF")
	}
	if _, err := q.Take(); err != ErrClosed {
		t.Fatalf("explicit abandonment: %v", err)
	}
	messageMatches(t, held, []byte{'a'})
	if err := held.Return(); err != nil {
		t.Fatal(err)
	}
	p.state.stop(e)
	f.settled(c)
	p.state.settle(e)
	if p.Stats().Used != (Resources{}) || p.Stats().Residents != 0 {
		t.Fatal("abandoned input prevented retirement")
	}
}

func TestAssemblyEndAfterDrainedEOFPreservesCause(t *testing.T) {
	notices := 0
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 1,
		OnEnd: func(_ Endpoint, d Direction) {
			if d == Input {
				notices++
			}
		}})
	q, _ := f.Inbox(e)
	f.receive(context.Background(), &f.conns[e.slot], &uring.CQEView{})
	for range 2 {
		if err := f.End(e, Input); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Take(); err != io.EOF {
			t.Fatalf("drained EOF changed: %v", err)
		}
	}
	if notices != 1 {
		t.Fatalf("input end notices: %d", notices)
	}
}

// The internal frontier is observed only to synchronize the test with the
// actual EOF CQE; all acquisition, input, abandonment and retirement use TCP.
func TestAssemblyTCPEndAfterEOF(t *testing.T) {
	testAssemblyTCPAbandonAfterEOF(t, func(f *Framed, e Endpoint) error { return f.End(e, Input) })
}

func TestAssemblyTCPAbortAfterEOF(t *testing.T) {
	testAssemblyTCPAbandonAfterEOF(t, (*Framed).Abort)
}

func testAssemblyTCPAbandonAfterEOF(t *testing.T, abandon func(*Framed, Endpoint) error) {
	t.Helper()
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Outbound: 1, Reservations: 32, ControlReservations: 1,
		Budget: Resources{Bytes: 1 << 20, Blocks: 64, Records: 16, Spans: 64, Requests: 4, Receipts: 8, Waiters: 16}, ControlReserve: Resources{Requests: 2}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFramed(FramedOptions{Residents: 1, Messages: 3})
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultRuntimeOptions()
	opts.Policy, opts.Framed = p, f
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	rt, err := NewRuntime(NoopHandler{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := rt.Connect("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	e, ok := rt.Endpoint(conn)
	if !ok {
		t.Fatal("missing admitted endpoint")
	}
	until := func(ready func() bool) {
		t.Helper()
		var backoff iox.Backoff
		backoff.SetMax(100 * time.Microsecond)
		due := time.Now().Add(2 * time.Second)
		for time.Now().Before(due) {
			err := rt.Poll()
			if err != nil && err != ErrWouldBlock {
				t.Fatal(err)
			}
			if ready() {
				return
			}
			if err == nil {
				backoff.Reset()
			} else {
				backoff.Wait()
			}
		}
		t.Fatal("owner frontier timed out")
	}
	until(func() bool { _, pending := rt.pendingConns[conn]; return !pending })
	_ = ln.SetDeadline(time.Now().Add(time.Second))
	peer, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err := peer.Write([]byte{1, 'a', 1, 'b'}); err != nil {
		t.Fatal(err)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	c := &f.conns[e.slot]
	until(func() bool { return c.inputEnd })
	q, _ := f.Inbox(e)
	held, err := q.Take()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Return() })
	if err := f.End(e, Output); err != nil {
		t.Fatal(err)
	}
	until(func() bool { return c.outputDone })
	if err := abandon(f, e); err != nil {
		t.Fatal(err)
	}
	if unexpected, err := q.Take(); err != ErrClosed {
		if err == nil {
			_ = unexpected.Return()
		}
		t.Fatalf("abandoned queue delivered after EOF: %v", err)
	}
	messageMatches(t, held, []byte{'a'})
	if p.Stats().Residents != 1 {
		t.Fatal("consumer ownership ended with input abandonment")
	}
	if err := held.Return(); err != nil {
		t.Fatal(err)
	}
	until(func() bool { return p.Stats().Residents == 0 })
	if p.Stats().Used != (Resources{}) {
		t.Fatal("input abandonment leaked capacity")
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if n, err := peer.Read(b[:]); n != 0 || err != io.EOF {
		t.Fatalf("peer end: %d, %v", n, err)
	}
}

func TestAssemblyStopCauseAfterEOF(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drain bool
		cause error
		want  error
	}{
		{"queued", false, nil, ErrClosed},
		{"drained", true, nil, io.EOF},
		{"failed", false, ErrDeadline, ErrDeadline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Messages: 3})
			c := &f.conns[e.slot]
			q, _ := f.Inbox(e)
			feedAssembly(t, f, e, []byte{1, 'a', 1, 'b'}, 4)
			held, err := q.Take()
			if err != nil {
				t.Fatal(err)
			}
			if tc.drain {
				m, err := q.Take()
				if err != nil {
					t.Fatal(err)
				}
				if err := m.Return(); err != nil {
					t.Fatal(err)
				}
			}
			f.receive(context.Background(), c, &uring.CQEView{})
			c.inputErr = tc.cause
			p.state.stop(e)
			f.stop(c)
			f.settled(c)
			p.state.settle(e)
			if _, err := q.Take(); err != tc.want {
				t.Fatalf("stop cause: %v, want %v", err, tc.want)
			}
			messageMatches(t, held, []byte{'a'})
			if err := held.Return(); err != nil {
				t.Fatal(err)
			}
			if p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
				t.Fatal("stop retained capacity after consumer return")
			}
		})
	}
}
