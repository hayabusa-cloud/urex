// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package roomview

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/examples/lobbytcp"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
	"code.hybscloud.com/urex/lobby/bridge"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

type listener struct {
	address string
	err     error
}

// Only this goroutine touches the runtime and the origin. Stop while the
// clients are still connected so retirement needs the other owner's help.
func serve(o *bridge.Origin, p lobby.Player, ready chan<- listener, stop <-chan struct{}) error {
	opts := urex.DefaultRuntimeOptions()
	opts.MaxConnections, opts.MaxPendingSends, opts.MaxPendingSendBytes = 2, 1, 128
	opts.Options = append(opts.Options, func(u *uring.Options) {
		u.Entries, u.LockedBufferMem, u.ReadBufferNum = uring.EntriesNano, uring.BufferSizeLarge, uring.EntriesNano
	})
	server, err := lobbytcp.New(o, lobbytcp.Access{
		Identify: func(urex.ConnContext) lobby.Player { return p },
		Permit:   func(lobby.Player, lobby.Session) bool { return true },
	}, opts)
	if err != nil {
		ready <- listener{err: err}
		return err
	}
	addr, err := server.Start(context.Background(), "127.0.0.1:0")
	ready <- listener{addr, err}
	var idle iox.Backoff
	idle.SetBase(20 * time.Microsecond)
	idle.SetMax(100 * time.Microsecond)
active:
	for err == nil {
		select {
		case <-stop:
			break active
		default:
		}
		err = server.Poll()
		if iox.IsWouldBlock(err) {
			idle.Wait()
			err = nil
		} else {
			idle.Reset()
		}
	}
	server.Seal()
	drain := server.Shutdown()
	if errors.Is(drain, urex.ErrDrainTimeout) {
		drain = server.Shutdown()
	}
	return errors.Join(err, drain)
}

type pair struct {
	*game
	owner    *bridge.Owner
	clients  [2]net.Conn
	sessions [2]lobby.Session
	timeout  *time.Timer
}

func startPair(t testing.TB) *pair {
	t.Helper()
	p := &pair{game: newGame(t)}
	b, err := bridge.New(p.rooms, 2, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	p.owner = b
	stop, done := make(chan struct{}), make(chan error, 2)
	loops := 0
	t.Cleanup(func() {
		close(stop)
		for _, c := range p.clients {
			if c != nil {
				defer c.Close()
			}
		}
		timer := time.NewTimer(6 * time.Second)
		defer timer.Stop()
		for loops > 0 {
			if b.Step(p.change) {
				continue
			}
			select {
			case <-timer.C:
				t.Fatal("loop shutdown stalled")
			case <-b.Ready():
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
				loops--
			}
		}
		p.check(t)
		if p.seats != [2]lobby.Membership{} || !b.Origin(0).Settled() || !b.Origin(1).Settled() {
			t.Error("unsettled session")
		}
		if err := p.world.Close(); err != nil || !p.world.Settled() {
			t.Error("world drain", err)
		}
	})
	for i := range p.clients {
		ready := make(chan listener, 1)
		loops++
		go func() { done <- serve(b.Origin(i), lobby.Player(i+1), ready, stop) }()
		l := <-ready
		if l.err != nil {
			t.Fatal(l.err)
		}
		c, err := net.DialTimeout("tcp4", l.address, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		p.clients[i] = c
		if err := c.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			t.Fatal(err)
		}
		p.decide(t)
		d := readReply(t, c)
		if d.Sequence != 0 || d.Result != lobby.OK || d.Decided || int(d.Session.Slot) != i {
			t.Fatal("claim", d)
		}
		p.sessions[i] = d.Session
	}
	return p
}

func (p *pair) decide(t testing.TB) {
	// The owner waits on one turn at a time, including the initial claims.
	const limit = 3 * time.Second
	if p.timeout == nil {
		p.timeout = time.NewTimer(limit)
	} else {
		p.timeout.Reset(limit)
	}
	defer p.timeout.Stop()
	for !p.owner.Step(p.change) {
		select {
		case <-p.timeout.C:
			t.Fatal("missing owner turn")
		case <-p.owner.Ready():
		}
	}
}

func send(t testing.TB, c net.Conn, q lobby.Request, path, split bool) {
	var body [match.MaxRequest]byte
	n := match.Encode(&body, q, path)
	if n == 0 {
		t.Fatal("invalid request", q)
	}
	var frame [1 + match.MaxRequest]byte
	frame[0] = byte(n)
	copy(frame[1:], body[:n])
	buf := frame[:1+n]
	if split {
		if _, err := c.Write(buf[:1]); err != nil {
			t.Fatal(err)
		}
		buf = buf[1:]
	}
	if _, err := c.Write(buf); err != nil {
		t.Fatal(err)
	}
}

func readReply(t testing.TB, c net.Conn) lobby.Decision {
	var buf [1 + match.ReplySize]byte
	if _, err := io.ReadFull(c, buf[:]); err != nil {
		t.Fatal(err)
	}
	d, ok := match.ReadReply(buf[1:])
	if !ok || buf[0] != match.ReplySize || match.Reply(d) != [match.ReplySize]byte(buf[1:]) {
		t.Fatal("reply", buf)
	}
	return d
}

func TestTwoLoops(t *testing.T) {
	p := startPair(t)
	ref, a, b := claimedGame(t)
	if p.sessions != [2]lobby.Session{a, b} {
		t.Fatal("different initial claims", p.sessions)
	}
	var image publication
	compare := func() {
		t.Helper()
		if actual := p.check(t); actual != image {
			t.Fatal("different publication", actual, image)
		}
	}
	paused := false
	run := func(i int, q lobby.Request, path bool, result lobby.Result) lobby.Decision {
		t.Helper()
		send(t, p.clients[i], q, path, !path)
		p.decide(t)
		got := readReply(t, p.clients[i])
		pending := match.Pending{Session: p.sessions[i], Request: q}
		want, x := ref.rooms.Decide(p.sessions[i], q)
		ref.change(x)
		if !want.Decided || want.Result != result || pending.Step(got).Observe() != want {
			t.Fatal("decision", q, got, want, result)
		}
		if p.seats != ref.seats || p.world.Revision() != ref.world.Revision() {
			t.Fatal("different owner state", q, p.seats, ref.seats)
		}
		image = ref.check(t)
		if !paused {
			compare()
		}
		return got
	}
	fill := lobby.Request{Op: lobby.Fill, Sequence: 1}
	first := run(0, fill, false, lobby.OK)
	if run(0, fill, true, lobby.OK) != first {
		t.Fatal("alias changed the grant")
	}

	// Reopening changes the next placement, even though the last refusal
	// still has to replay and neither administrative turn changes the view.
	room := first.Membership.Room
	setOpen := func(open bool) {
		t.Helper()
		if !p.rooms.SetOpen(room, open) || !ref.rooms.SetOpen(room, open) {
			t.Fatal("missing room", room)
		}
	}
	setOpen(false)
	refused := run(1, fill, true, lobby.PoolFull)
	setOpen(true)
	if run(1, fill, false, lobby.PoolFull) != refused {
		t.Fatal("alias changed the refusal")
	}
	joined := run(1, lobby.Request{Op: lobby.Join, Sequence: 2, Target: room}, true, lobby.OK)
	run(1, lobby.Request{Op: lobby.Leave, Sequence: 3, Seat: joined.Membership}, false, lobby.OK)
	joined = run(1, lobby.Request{Op: lobby.Fill, Sequence: 4}, false, lobby.OK)

	// Keep both command loops live while the TCP owner's views miss four
	// changes. The direct owner publishes each of the four revisions.
	observer := p.views[0]
	before, direct := observer.Position(), ref.views[0].Position()
	paused = true
	for _, seq := range []uint64{5, 7} {
		run(1, lobby.Request{Op: lobby.Leave, Sequence: seq, Seat: joined.Membership}, true, lobby.OK)
		joined = run(1, lobby.Request{Op: lobby.Fill, Sequence: seq + 1}, false, lobby.OK)
	}
	status := run(0, lobby.Request{Op: lobby.Status, Sequence: 2}, true, lobby.OK)
	if status.Membership != first.Membership {
		t.Fatal("observer lost its seat", status)
	}
	if observer.Position() != before || p.world.Revision() != before.Revision+4 {
		t.Fatal("unexpected progress", observer.Position(), p.world.Revision())
	}
	compare()
	if p.views[0] != observer || observer.Position().Generation != before.Generation+1 ||
		ref.views[0].Position().Generation != direct.Generation {
		t.Fatal("only the delayed observer should reset", observer.Position(), ref.views[0].Position())
	}
}

// Sample the entire process, including the two idle runtimes in TCP cases.
func processCPU(b *testing.B) int64 {
	const processClock = 2 // Linux CLOCK_PROCESS_CPUTIME_ID
	var ts zcall.Timespec
	if _, errno := zcall.Syscall4(syscall.SYS_CLOCK_GETTIME, processClock, uintptr(unsafe.Pointer(&ts)), 0, 0); errno != 0 {
		b.Fatal(zcall.Errno(errno))
	}
	return ts.Sec*int64(time.Second) + ts.Nsec
}

// Time the same stationary leave and reentry workload with and without TCP.
// Each sample starts at issue. The owner drives the checkpoint after the reply.
func BenchmarkRoomRoundTrip(b *testing.B) {
	for _, name := range []string{"direct", "tcp", "tcp-delayed"} {
		b.Run(name, func(b *testing.B) {
			network := name != "direct"
			setup := time.Now()
			var p *pair
			if network {
				p = startPair(b)
			} else {
				p = &pair{game: newGame(b)}
				for i := range p.sessions {
					s := lobby.Session{Slot: uint32(i), Generation: 1}
					if p.rooms.Claim(s, lobby.Player(i+1)) != lobby.OK {
						b.Fatal("claim")
					}
					p.sessions[i] = s
				}
				b.Cleanup(func() {
					for _, s := range p.sessions {
						p.change(p.rooms.Retire(s))
					}
					p.sync(b)
					if err := p.world.Close(); err != nil || !p.world.Settled() {
						b.Fatal(err)
					}
				})
			}
			provision := time.Since(setup)
			const limit = 4096
			var times [3][limit]int64
			var stalled time.Duration
			turn := func(i int, q lobby.Request, sample int) {
				start := time.Now()
				var d lobby.Decision
				if network {
					send(b, p.clients[i], q, false, false)
					if name == "tcp-delayed" && i == 1 {
						since := time.Now()
						time.Sleep(200 * time.Microsecond)
						stalled += time.Since(since)
					}
					p.decide(b)
				} else {
					var x lobby.Change
					d, x = p.rooms.Decide(p.sessions[i], q)
					p.change(x)
				}
				times[0][sample] = time.Since(start).Nanoseconds()
				if network {
					d = readReply(b, p.clients[i])
				}
				times[1][sample] = time.Since(start).Nanoseconds()
				pending := match.Pending{Session: p.sessions[i], Request: q}
				if !pending.Step(d).Observe().Decided || d.Result != lobby.OK {
					b.Fatal(d)
				}
				p.sync(b)
				times[2][sample] = time.Since(start).Nanoseconds()
			}
			turn(0, lobby.Request{Op: lobby.Fill, Sequence: 1}, 0)
			first := times[2][0]
			idle, cpu := time.Now(), processCPU(b)
			time.Sleep(100 * time.Millisecond)
			cpu = processCPU(b) - cpu
			idleWall := time.Since(idle)
			seq := uint64(0)
			b.ReportAllocs()
			for b.Loop() {
				q := lobby.Request{Op: lobby.Fill, Sequence: seq + 1}
				if m := p.seats[1]; m.Generation != 0 {
					q.Op, q.Seat = lobby.Leave, m
				}
				turn(1, q, int(seq%limit))
				seq++
			}
			b.ReportMetric(float64(provision.Nanoseconds()), "setup-ns")
			b.ReportMetric(float64(first), "first-checkpoint-ns")
			b.ReportMetric(float64(cpu)*1000/float64(idleWall), "idle-CPU-ms/s")
			b.ReportMetric(float64(stalled)/float64(b.N), "owner-delay-ns/op")
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "turns/s")
			for i, stage := range []string{"decision", "reply", "checkpoint"} {
				s := times[i][:min(b.N, limit)]
				slices.Sort(s)
				b.ReportMetric(float64(s[(len(s)-1)/2]), stage+"-p50-ns")
				b.ReportMetric(float64(s[(99*len(s)-1)/100]), stage+"-p99-ns")
			}
		})
	}
}
