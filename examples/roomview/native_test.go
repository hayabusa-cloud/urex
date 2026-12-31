// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package roomview

import (
	"bufio"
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
func serve(o *bridge.Origin, access lobbytcp.Access, ready chan<- listener, stop <-chan struct{}) error {
	opts := urex.DefaultRuntimeOptions()
	opts.MaxConnections, opts.MaxPendingSends, opts.MaxPendingSendBytes = 2, 1, 128
	opts.Options = append(opts.Options, func(u *uring.Options) {
		u.Entries, u.LockedBufferMem, u.ReadBufferNum = uring.EntriesNano, uring.BufferSizeLarge, uring.EntriesNano
	})
	server, err := lobbytcp.New(o, access, opts)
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

func startPair(t testing.TB, permit func(lobby.Player, lobby.Session) bool) *pair {
	t.Helper()
	if permit == nil {
		permit = func(lobby.Player, lobby.Session) bool { return true }
	}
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
		access := lobbytcp.Access{
			Identify: func(urex.ConnContext) lobby.Player { return lobby.Player(i + 1) },
			Permit:   permit,
		}
		go func() { done <- serve(b.Origin(i), access, ready, stop) }()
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

func readReply(t testing.TB, c io.Reader) lobby.Decision {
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
	p := startPair(t, nil)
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

func TestRefusalCrossesRetry(t *testing.T) {
	t.Run("granted", func(t *testing.T) { crossRefusal(t, false) })
	t.Run("revoked", func(t *testing.T) { crossRefusal(t, true) })
}

func crossRefusal(t *testing.T, revoke bool) {
	// While the owner is paused, B has no answers to offer. Each grant
	// check then identifies an input, independent of TCP segmentation.
	watch := make(chan chan struct{}, 1)
	revoked := make(chan struct{})
	p := startPair(t, func(player lobby.Player, _ lobby.Session) bool {
		if player == 2 {
			select {
			case <-revoked:
				return false
			case seen := <-watch:
				close(seen)
			default:
			}
		}
		return true
	})
	ref, a, b := claimedGame(t)
	fill := lobby.Request{Op: lobby.Fill, Sequence: 1}
	send(t, p.clients[0], fill, false, false)
	p.decide(t)
	seat := ref.decide(t, a, fill)
	if readReply(t, p.clients[0]) != seat || p.check(t) != ref.check(t) {
		t.Fatal("initial placement")
	}

	// Close the only room to new players. Leave B's refusal unread.
	room := seat.Membership.Room
	if !p.rooms.SetOpen(room, false) || !ref.rooms.SetOpen(room, false) {
		t.Fatal("missing room", room)
	}
	send(t, p.clients[1], fill, true, false)
	p.decide(t)
	refused, x := ref.rooms.Decide(b, fill)
	if !refused.Decided || refused.Result != lobby.PoolFull || x != (lobby.Change{}) {
		t.Fatal(refused, x)
	}
	in := bufio.NewReader(p.clients[1])
	if _, err := in.Peek(1); err != nil {
		t.Fatal(err)
	}
	leave := lobby.Request{Op: lobby.Leave, Sequence: 2, Seat: seat.Membership}
	send(t, p.clients[0], leave, true, false)
	p.decide(t)
	left := ref.decide(t, a, leave)
	empty := ref.check(t)
	if readReply(t, p.clients[0]) != left || p.check(t) != empty {
		t.Fatal("departure diverged")
	}

	input := func(q lobby.Request, path bool) {
		t.Helper()
		seen := make(chan struct{})
		watch <- seen
		send(t, p.clients[1], q, path, !path)
		select {
		case <-seen:
		case <-time.After(3 * time.Second):
			t.Fatal("missing input", q)
		}
	}
	input(fill, false)
	pending := match.Pending{Session: b, Request: fill}
	if got := pending.Step(readReply(t, in)).Observe(); got != refused {
		t.Fatal("original refusal", got, refused)
	}
	next := lobby.Request{Op: lobby.Fill, Sequence: 2}
	input(next, true)
	if revoke {
		close(revoked)
	}

	// The loop must finish admitting the successor before it can offer
	// the retry's answer. Only the successor may create a new room.
	p.decide(t)
	if again, delta := ref.rooms.Decide(b, fill); again != refused || delta != (lobby.Change{}) || p.check(t) != empty {
		t.Fatal("replay changed the room", again, delta)
	}
	p.decide(t)
	if revoke {
		// The second owner turn must retire B without publishing the fill.
		ref.change(ref.rooms.Retire(b))
		if p.check(t) != empty || ref.check(t) != empty {
			t.Fatal("revoked successor changed the room")
		}
		if _, err := in.ReadByte(); err != io.EOF {
			t.Fatal("expected close without a reply", err)
		}
		if p.owner.Step(p.change) {
			t.Fatal("extra owner turn after retirement")
		}
		return
	}
	want := ref.decide(t, b, next)
	got := readReply(t, in)
	if got != want || got.Membership.Room.Generation <= room.Generation || p.check(t) != ref.check(t) {
		t.Fatal("successor", got, want)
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

// A joins once. B alternates between filling the remaining seat and leaving.
// Only the client's last matched decision can supply the seat for a leave.
func nextRequest(last lobby.Decision) lobby.Request {
	q := lobby.Request{Sequence: last.Sequence + 1, Op: lobby.Fill}
	if last.Membership.Generation != 0 {
		q.Op, q.Seat = lobby.Leave, last.Membership
	}
	return q
}

type roomRun struct {
	*pair
	initial uint64
	a, b    lobby.Decision // last matched reply for each player
}

func newRoomRun(t testing.TB, network bool) *roomRun {
	var p *pair
	if network {
		p = startPair(t, nil)
	} else {
		g, a, b := claimedGame(t)
		p = &pair{game: g, sessions: [2]lobby.Session{a, b}}
	}
	return &roomRun{pair: p, initial: p.world.Revision()}
}

// A's admission and each turn by B must advance the world exactly once.
// Predict the checkpoint from the replies alone, including both players' bytes.
func (r *roomRun) expected() publication {
	want := publication{
		revision: r.initial + 1 + r.b.Sequence,
		seats:    [2]lobby.Membership{r.a.Membership},
		values:   [2][2]byte{{'A'}},
	}
	if r.b.Sequence%2 == 1 {
		want.seats[1] = r.b.Membership
		want.values = [2][2]byte{{'A', 'B'}, {'A', 'B'}}
	}
	return want
}

type timing struct {
	decision, reply, checkpoint, stalled time.Duration
}

func (r *roomRun) turn(t testing.TB, delay time.Duration) timing {
	i, last := 1, &r.b
	if !r.a.Decided {
		i, last = 0, &r.a
	}
	q := nextRequest(*last)
	var d lobby.Decision
	var sample timing
	start := time.Now()
	if c := r.clients[i]; c != nil {
		send(t, c, q, false, false)
		if delay > 0 {
			since := time.Now()
			time.Sleep(delay)
			sample.stalled = time.Since(since)
		}
		r.decide(t)
		sample.decision = time.Since(start)
		d = readReply(t, c)
		sample.reply = time.Since(start)
	} else {
		var x lobby.Change
		d, x = r.rooms.Decide(r.sessions[i], q)
		r.change(x)
		sample.decision = time.Since(start)
		sample.reply = sample.decision // The owner returns the reply directly.
	}
	pending := match.Pending{Session: r.sessions[i], Request: q}
	answer := pending.Step(d).Observe()
	if !answer.Decided || answer.Result != lobby.OK {
		t.Fatal("unexpected reply", q, d)
	}
	r.sync(t)
	sample.checkpoint = time.Since(start)

	*last = answer
	if got, want := r.published(t), r.expected(); got != want {
		t.Fatal("checkpoint", q, got, "want", want)
	}
	return sample
}

func TestRoomRoundTrip(t *testing.T) {
	for _, name := range []string{"direct", "tcp"} {
		t.Run(name, func(t *testing.T) {
			r := newRoomRun(t, name == "tcp")
			r.turn(t, 0)
			var generation, observation uint64
			for range 4 {
				r.turn(t, 0)
				m := r.b.Membership
				obs, _, _ := r.views[0].Lookup(2)
				if m.Generation <= generation || obs == observation {
					t.Fatal("reentry reused a seat or observation", m, obs)
				}
				generation, observation = m.Generation, obs
				r.turn(t, 0)
			}
		})
	}
}

// Two successful fills in place of leave and reentry give the same final
// visibility without advancing the seat or revision.
func TestUnchangedFill(t *testing.T) {
	r := newRoomRun(t, false)
	r.turn(t, 0)
	r.turn(t, 0)
	before := r.published(t)
	for _, seq := range []uint64{2, 3} {
		q := lobby.Request{Sequence: seq, Op: lobby.Fill}
		pending := match.Pending{Session: r.sessions[1], Request: q}
		r.b = pending.Step(r.game.decide(t, pending.Session, q)).Observe()
		if !r.b.Decided || r.b.Membership != before.seats[1] {
			t.Fatal("expected another success in the same seat", r.b)
		}
	}
	// Even the seats in the replies agree. Only the revision exposes the gap.
	want := before
	want.revision += 2
	if got, predicted := r.check(t), r.expected(); got != before || predicted != want {
		t.Fatal("expected a two-revision gap", got, predicted)
	}
}

// Each sample starts at issue. The owner drives the checkpoint after the reply.
func BenchmarkRoomRoundTrip(b *testing.B) {
	for _, name := range []string{"direct", "tcp", "tcp-delayed"} {
		b.Run(name, func(b *testing.B) {
			setup := time.Now()
			r := newRoomRun(b, name != "direct")
			provision := time.Since(setup)
			first := r.turn(b, 0).checkpoint
			idle, cpu := time.Now(), processCPU(b)
			time.Sleep(100 * time.Millisecond)
			cpu = processCPU(b) - cpu
			idleWall := time.Since(idle)
			var delay, stalled time.Duration
			if name == "tcp-delayed" {
				delay = 200 * time.Microsecond
			}
			const limit = 4096
			var times [3][limit]int64
			b.ReportAllocs()
			for b.Loop() {
				sample := r.turn(b, delay)
				i := (r.b.Sequence - 1) % limit
				times[0][i] = sample.decision.Nanoseconds()
				times[1][i] = sample.reply.Nanoseconds()
				times[2][i] = sample.checkpoint.Nanoseconds()
				stalled += sample.stalled
			}
			if r.b.Sequence != uint64(b.N) {
				b.Fatal("turn count", r.b.Sequence, b.N)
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
