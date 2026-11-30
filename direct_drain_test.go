// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func drainStream(t *testing.T, batch int) *urex.StreamBackend {
	t.Helper()
	opts := urex.BackendOptions{MaxCompletions: batch, Options: []func(*uring.Options){func(o *uring.Options) {
		o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18
	}}}
	s, err := urex.NewStreamBackend(opts)
	if err != nil {
		t.Skipf("NewStreamBackend unavailable: %v", err)
	}
	return s
}

func drainListener(t *testing.T) (net.Listener, int32) {
	t.Helper()
	l := lifetimePeer(t)
	raw, err := l.(*net.TCPListener).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var fd int32
	if err := raw.Control(func(n uintptr) { fd = int32(n) }); err != nil {
		t.Fatal(err)
	}
	return l, fd
}

func quietPollFD(t *testing.T) int32 {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = read.Close(); _ = write.Close() })
	return int32(read.Fd())
}

func awaitDrainStep(t *testing.T, step func() bool) {
	t.Helper()
	var backoff iox.Backoff
	due := time.Now().Add(3 * time.Second)
	for time.Now().Before(due) {
		if step() {
			return
		}
		backoff.Wait()
	}
	t.Fatal("retirement did not complete")
}

func TestLoopCancelAcrossPeerEOF(t *testing.T) {
	for _, offerFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("offerFirst=%t", offerFirst), func(t *testing.T) {
			s := drainStream(t, 1)
			defer s.Ring().Stop()
			var pair [2]int32
			if err := zcall.Socketpair(zcall.AF_UNIX, zcall.SOCK_STREAM, 0, &pair); err != 0 {
				t.Fatal(zcall.Errno(err))
			}
			defer zcall.Close(uintptr(pair[0]))
			defer zcall.Close(uintptr(pair[1]))
			id, err := s.Subscribe(urex.ReceiveMultiShotOp{FD: pair[0]})
			if err != nil {
				t.Fatal(err)
			}
			cancel := s.CancelExpr(id)
			if err := zcall.Shutdown(uintptr(pair[1]), zcall.SHUT_WR); err != 0 {
				t.Fatal(zcall.Errno(err))
			}
			// A full one-slot foreign queue proves the EOF is already available.
			var native [1]urex.Completion
			awaitDrainStep(t, func() bool {
				n, err := s.Backend().Poll(native[:])
				if n != 0 || err != nil && !iox.IsWouldBlock(err) {
					t.Fatal(n, err)
				}
				return iox.IsWouldBlock(err)
			})
			loop := takt.NewLoop[*urex.LoopBackend, int32](urex.NewLoopBackend(s.Backend()), 2)
			for _, expr := range []kont.Expr[int32]{cancel, backendNopExpr()} {
				if _, done, err := loop.SubmitExpr(expr); err != nil || done {
					t.Fatal(done, err)
				}
			}
			if offerFirst {
				if res, err := loop.Poll(); len(res) != 0 || err != nil {
					t.Fatal(res, err)
				}
			}
			var stream [1]takt.StreamCompletion[urex.CQEResult]
			if n, err := s.Poll(stream[:]); n != 1 || err != nil || stream[0].ID != id ||
				stream[0].More || !stream[0].HasValue || stream[0].Value.Res != 0 || stream[0].EventErr != nil {
				t.Fatal(n, err, stream)
			}
			var replies []int32
			awaitDrainStep(t, func() bool {
				got, err := loop.Poll()
				if err != nil {
					t.Fatal(err)
				}
				replies = append(replies, got...)
				return loop.Pending() == 0
			})
			slices.Sort(replies)
			if !slices.Equal(replies, []int32{-int32(zcall.ENOENT), 0}) || s.Drain() != nil {
				t.Fatal(replies)
			}
		})
	}
}

func TestLoopMissingRouteReply(t *testing.T) {
	s := drainStream(t, 1)
	defer s.Ring().Stop()
	a := urex.NewLoopBackend(s.Backend())
	other := urex.NewLoopBackend(newTestBackend(t))
	_, missing := kont.StepExpr(s.CancelExpr(takt.NewRouteID(1, 1)))
	defer missing.Discard()
	_, zero := kont.StepExpr(s.CancelExpr(takt.RouteID{}))
	defer zero.Discard()
	if _, err := other.Submit(missing.Op()); err != takt.ErrUnknownSubscription {
		t.Fatal("foreign stream", err)
	}
	if _, err := a.Submit(zero.Op()); err != takt.ErrUnknownSubscription {
		t.Fatal("zero route", err)
	}
	if tok, err := a.Submit(missing.Op()); tok != 0 || err != nil {
		t.Fatal(tok, err)
	}
	if n, err := a.Poll(nil); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := a.Submit(missing.Op()); !iox.IsWouldBlock(err) {
		t.Fatal("lost the local reply across an empty poll", err)
	}
	native, err := a.Submit(urex.NopOp{})
	if err != nil || native == 0 {
		t.Fatal(native, err)
	}
	var out [1]takt.Completion
	if n, err := a.Poll(out[:]); n != 1 || err != nil || out[0].Token != 0 ||
		out[0].Value != -int32(zcall.ENOENT) || !errors.Is(out[0].Err, zcall.Errno(zcall.ENOENT)) {
		t.Fatal(n, err, out)
	}
	if _, err := a.Submit(missing.Op()); !iox.IsWouldBlock(err) {
		t.Fatal("another miss displaced the native poll", err)
	}
	awaitDrainStep(t, func() bool {
		n, err := a.Poll(out[:])
		if err != nil || n == 1 && (out[0].Token != native || out[0].Value != int32(0)) {
			t.Fatal(n, err, out)
		}
		return n == 1
	})
	if tok, err := a.Submit(missing.Op()); tok != 0 || err != nil {
		t.Fatal("the local slot did not reopen", tok, err)
	}
	if n, err := a.Poll(out[:]); n != 1 || err != nil || out[0].Token != 0 {
		t.Fatal(n, err, out)
	}
}

type embeddedCancel struct{ urex.CancelOp }
type embeddedNop struct{ urex.NopOp }
type scalarCancel struct {
	urex.CancelOp
	embeddedNop
	kont.Phantom[int32]
}
type scalarRemove struct {
	urex.PollRemoveOp
	kont.Phantom[int32]
}

func TestBackendControlAtFullCapacity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		control func(takt.Token) kont.Operation
	}{
		{"cancel", func(t takt.Token) kont.Operation { return urex.CancelOp{Target: t} }},
		{"poll removal", func(t takt.Token) kont.Operation { return &urex.PollRemoveOp{Target: t} }},
		{"promoted cancel", func(t takt.Token) kont.Operation { return scalarCancel{CancelOp: urex.CancelOp{Target: t}} }},
		{"promoted poll removal", func(t takt.Token) kont.Operation { return &scalarRemove{PollRemoveOp: urex.PollRemoveOp{Target: t}} }},
	} {
		t.Run(tc.name, func(t *testing.T) { checkControlAtCapacity(t, tc.control) })
	}
}

func checkControlAtCapacity(t *testing.T, control func(takt.Token) kont.Operation) {
	t.Helper()
	b := newTestBackend(t)
	fd := quietPollFD(t)
	var targets [uring.EntriesPico]takt.Token
	var out [2]urex.Completion
	for i := range targets {
		tok, err := b.Submit(urex.PollAddOp{FD: fd, Events: uring.EPOLLIN})
		if err != nil {
			t.Fatal(err)
		}
		targets[i] = tok
		if n, err := b.Poll(out[:]); n != 0 || err != nil {
			t.Fatalf("quiet poll %d %v", n, err)
		}
	}
	if _, err := b.Submit(urex.NopOp{}); !errors.Is(err, iox.ErrWouldBlock) {
		t.Fatal("ordinary pool is not full", err)
	}
	var ordinary struct {
		urex.NopOp
		embeddedCancel
	}
	ordinary.CancelOp.Target = targets[0]
	if _, err := b.Submit(ordinary); !iox.IsWouldBlock(err) {
		t.Fatal("a deeper cancel funded an ordinary operation", err)
	}
	var ambiguous struct {
		urex.CancelOp
		urex.NopOp
	}
	if _, err := b.Submit(ambiguous); !errors.Is(err, uring.ErrInvalidParam) {
		t.Fatal("ambiguous native operation", err)
	}
	for _, tok := range targets {
		ctrl, err := b.Submit(control(tok))
		if err != nil {
			t.Fatal(err)
		}
		want := map[takt.Token]int32{tok: -int32(zcall.ECANCELED), ctrl: 0}
		awaitDrainStep(t, func() bool {
			n, err := b.Poll(out[:])
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range out[:n] {
				res, exists := want[c.Token]
				if !exists || c.Value.Res != res {
					t.Fatalf("completion %+v, awaiting %v", c, want)
				}
				delete(want, c.Token)
			}
			return len(want) == 0
		})
	}
}

// The loop owns every one-shot reply. The stream owner still receives each
// target's terminal event, even when all ordinary contexts start occupied.
func TestLoopRouteCancellations(t *testing.T) {
	s := drainStream(t, 1)
	defer s.Ring().Stop()
	loop := takt.NewLoop[*urex.LoopBackend, takt.RouteID](urex.NewLoopBackend(s.Backend()), int(uring.EntriesPico), takt.WithMaxCompletions(1))
	defer loop.Drain()
	_, fd := drainListener(t)
	var ids [uring.EntriesPico]takt.RouteID
	var events [1]takt.StreamCompletion[urex.CQEResult]
	for i := range ids {
		id, err := s.Subscribe(urex.AcceptMultiShotOp{ListenerFD: fd})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
		if n, err := s.Poll(events[:]); n != 0 || err != nil {
			t.Fatal(n, err)
		}
	}
	// Take a real operation from a suspension. Both the stream binding and
	// its route generation are checked when the loop offers the effect.
	other := newTestBackend(t)
	wrong := takt.NewRouteID(ids[0].Token(), ids[0].Generation()+1)
	for _, trial := range []struct {
		b  *urex.Backend
		id takt.RouteID
	}{{other, ids[0]}, {s.Backend(), wrong}} {
		_, susp := kont.StepExpr(s.CancelExpr(trial.id))
		tok, err := trial.b.Submit(susp.Op())
		susp.Discard()
		if tok != 0 || !errors.Is(err, takt.ErrUnknownSubscription) {
			t.Fatal(tok, err)
		}
	}
	replies, terminals := make(map[takt.RouteID]bool), make(map[takt.RouteID]bool)
	for i, id := range ids {
		replies[id], terminals[id] = true, true
		expr := s.CancelExpr(id)
		if i == 0 {
			expr = kont.ExprPerform(scalarCancel{CancelOp: urex.CancelOp{Target: id.Token()}})
		}
		_, done, err := loop.SubmitExpr(kont.ExprMap(expr, func(res int32) takt.RouteID {
			if res != 0 {
				t.Errorf("cancel %v returned %d", id, res)
			}
			return id
		}))
		if err != nil || done {
			t.Fatal(done, err)
		}
	}
	awaitDrainStep(t, func() bool {
		results, err := loop.Poll()
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range results {
			if !replies[id] {
				t.Fatal("unexpected control reply", id)
			}
			delete(replies, id)
		}
		n, err := s.Poll(events[:])
		if err != nil && !iox.IsWouldBlock(err) {
			t.Fatal(err)
		}
		for _, e := range events[:n] {
			if !terminals[e.ID] || e.More || e.HasValue || !errors.Is(e.EventErr, zcall.Errno(zcall.ECANCELED)) {
				t.Fatal(e)
			}
			delete(terminals, e.ID)
		}
		return len(replies) == 0 && len(terminals) == 0
	})
	if loop.Pending() != 0 || s.Drain() != nil {
		t.Fatal("incomplete settlement")
	}
}

func TestStreamDrainAfterLogicalAbandonment(t *testing.T) {
	for _, test := range []struct {
		name  string
		polls int
	}{{"streams", 0}, {"mixed", 4}} {
		t.Run(test.name, func(t *testing.T) {
			s := drainStream(t, 2)
			b := s.Backend()
			loop := takt.NewSubscriptionLoop[*urex.StreamBackend, urex.CQEResult](s, uring.EntriesPico)
			fd := quietPollFD(t)
			wantStreams := make(map[takt.RouteID]bool)
			polls := make([]takt.Token, 0, test.polls)
			var ones [2]urex.Completion
			var events [2]takt.StreamCompletion[urex.CQEResult]
			for range test.polls {
				tok, err := b.Submit(urex.PollAddOp{FD: fd, Events: uring.EPOLLIN})
				if err != nil {
					t.Fatal(err)
				}
				polls = append(polls, tok)
				if n, err := b.Poll(ones[:]); n != 0 || err != nil {
					t.Fatal(n, err)
				}
			}
			for range int(uring.EntriesPico) - test.polls {
				_, listenerFD := drainListener(t)
				sub, err := loop.Subscribe(urex.AcceptMultiShotOp{ListenerFD: listenerFD})
				if err != nil {
					t.Fatal(err)
				}
				wantStreams[sub.ID()] = true
				if a, err := loop.Poll(); len(a) != 0 || err != nil {
					t.Fatal(a, err)
				}
			}
			if n := loop.Drain(); n != len(wantStreams) || loop.Pending() != 0 {
				t.Fatal("logical retirement", n)
			}
			if err := s.Drain(); !errors.Is(err, iox.ErrWouldBlock) {
				t.Fatal("premature drain", err)
			}
			awaitDrainStep(t, func() bool {
				n, err := s.Poll(events[:])
				if err != nil && !errors.Is(err, iox.ErrWouldBlock) {
					t.Fatal(err)
				}
				for _, ev := range events[:n] {
					if !wantStreams[ev.ID] || ev.More || ev.HasValue || !errors.Is(ev.EventErr, zcall.Errno(zcall.ECANCELED)) {
						t.Fatal(ev)
					}
					delete(wantStreams, ev.ID)
				}
				n, err = b.Poll(ones[:])
				if n != 0 || err != nil && !errors.Is(err, iox.ErrWouldBlock) {
					t.Fatal(n, err)
				}
				err = s.Drain()
				if err != nil && !errors.Is(err, iox.ErrWouldBlock) {
					t.Fatal(err)
				}
				return err == nil
			})
			if len(wantStreams) != 0 || s.Drain() != nil {
				t.Fatal("missing stream terminals", wantStreams)
			}
			for _, target := range polls {
				ctrl, err := b.Submit(urex.PollRemoveOp{Target: target})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Drain(); !errors.Is(err, iox.ErrWouldBlock) {
					t.Fatal("pending named control", err)
				}
				seen := map[takt.Token]int32{target: -int32(zcall.ECANCELED), ctrl: 0}
				awaitDrainStep(t, func() bool {
					n, err := b.Poll(ones[:])
					if err != nil {
						t.Fatal(err)
					}
					for _, c := range ones[:n] {
						value, ok := seen[c.Token]
						if !ok || value != c.Value.Res {
							t.Fatal(c)
						}
						delete(seen, c.Token)
					}
					return len(seen) == 0
				})
			}
			if err := s.Drain(); err != nil {
				t.Fatal(err)
			}
			if err := s.Ring().Stop(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStreamSubmitCancelDeliversNamedResultAndLateAccept(t *testing.T) {
	s := drainStream(t, 1)
	ln, fd := drainListener(t)
	id, err := s.Subscribe(urex.AcceptMultiShotOp{ListenerFD: fd})
	if err != nil {
		t.Fatal(err)
	}
	stale := takt.NewRouteID(id.Token(), id.Generation()+1)
	if tok, err := s.SubmitCancel(stale); tok != 0 || !errors.Is(err, takt.ErrUnknownSubscription) {
		t.Fatal(tok, err)
	}
	client, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	b := s.Backend()
	var one [1]urex.Completion
	awaitDrainStep(t, func() bool {
		n, err := b.Poll(one[:])
		if n != 0 || err != nil && !errors.Is(err, iox.ErrWouldBlock) {
			t.Fatal(n, err)
		}
		return errors.Is(err, iox.ErrWouldBlock)
	})
	control, err := s.SubmitCancel(id)
	if err != nil || control == 0 {
		t.Fatal(control, err)
	}
	if err := s.Drain(); !errors.Is(err, iox.ErrWouldBlock) {
		t.Fatal("pending target and named cancel", err)
	}
	accepted := 0
	var target, ack bool
	var events [1]takt.StreamCompletion[urex.CQEResult]
	awaitDrainStep(t, func() bool {
		n, err := s.Poll(events[:])
		if err != nil && !errors.Is(err, iox.ErrWouldBlock) {
			t.Fatal(err)
		}
		for _, ev := range events[:n] {
			if ev.ID != id || target {
				t.Fatal(ev)
			}
			if ev.HasValue {
				if ev.Value.Res < 0 || ev.EventErr != nil {
					t.Fatal(ev)
				}
				if errno := zcall.Close(uintptr(ev.Value.Res)); errno != 0 {
					t.Fatal(zcall.Errno(errno))
				}
				accepted++
			}
			target = !ev.More
		}
		n, err = b.Poll(one[:])
		if err != nil && !errors.Is(err, iox.ErrWouldBlock) {
			t.Fatal(err)
		}
		for _, c := range one[:n] {
			if c.Token != control || c.Err != nil || ack {
				t.Fatal(c)
			}
			ack = true
		}
		return target && ack
	})
	if tok, err := s.SubmitCancel(id); tok != 0 || !errors.Is(err, takt.ErrUnknownSubscription) {
		t.Fatal("retired generation", tok, err)
	}
	if accepted != 1 || s.Drain() != nil {
		t.Fatal("completed accepts", accepted)
	}
	if err := s.Ring().Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamDrainWaitsForHiddenControl(t *testing.T) {
	for _, q := range []int{1, 2} {
		t.Run(fmt.Sprintf("queue_%d", q), func(t *testing.T) {
			s := drainStream(t, q)
			t.Cleanup(func() { _ = s.Ring().Stop() })
			b := s.Backend()
			var one [1]urex.Completion
			var events [2]takt.StreamCompletion[urex.CQEResult]
			var ids []takt.RouteID
			for range q {
				_, fd := drainListener(t)
				id, err := s.Subscribe(urex.AcceptMultiShotOp{ListenerFD: fd})
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
				if n, err := b.Poll(one[:]); n != 0 || err != nil {
					t.Fatal(n, err)
				}
				if errno := zcall.Shutdown(uintptr(fd), zcall.SHUT_RDWR); errno != 0 {
					t.Fatal(zcall.Errno(errno))
				}
			}
			// The one-shot owner queues all target terminals before cancel is issued.
			awaitDrainStep(t, func() bool {
				n, err := b.Poll(one[:])
				if n != 0 || err != nil && !iox.IsWouldBlock(err) {
					t.Fatal(n, err)
				}
				return iox.IsWouldBlock(err)
			})
			if err := s.Cancel(ids[0]); err != nil {
				t.Fatal(err)
			}
			n, err := s.Poll(events[:])
			if n != q || err != nil {
				t.Fatal(n, err)
			}
			for _, e := range events[:n] {
				i := slices.Index(ids, e.ID)
				if i < 0 || e.More || e.HasValue || e.EventErr == nil {
					t.Fatal(e)
				}
				ids = slices.Delete(ids, i, i+1)
			}
			for range 8 {
				n, err := b.Poll(one[:])
				if n != 0 || err != nil && !iox.IsWouldBlock(err) {
					t.Fatal(n, err)
				}
				if err := s.Drain(); !iox.IsWouldBlock(err) {
					t.Fatal("hidden reply still owed", err)
				}
			}
			awaitDrainStep(t, func() bool {
				n, err := s.Poll(events[:])
				if n != 0 || err != nil {
					t.Fatal(n, err)
				}
				err = s.Drain()
				if err != nil && !iox.IsWouldBlock(err) {
					t.Fatal(err)
				}
				return err == nil
			})
		})
	}
}

func TestRefusedControlCanRetryOnPrivateContext(t *testing.T) {
	s := drainStream(t, uring.EntriesPico)
	t.Cleanup(func() { _ = s.Ring().Stop() })
	b := s.Backend()
	for range uring.EntriesPico {
		if err := s.Ring().Nop(uring.ForFD(0)); err != nil {
			t.Fatal(err)
		}
	}
	if s.Ring().SQAvailable() != 0 {
		t.Fatal("expected full SQ")
	}
	if tok, err := b.Submit(urex.CancelOp{}); tok != 0 || !iox.IsWouldBlock(err) {
		t.Fatal(tok, err)
	}
	if err := s.Drain(); err != nil {
		t.Fatal("refused control created a debt", err)
	}
	var raw [uring.EntriesPico]uring.CQEView
	retired := 0
	awaitDrainStep(t, func() bool {
		n, err := s.Ring().Wait(raw[:])
		if err != nil && !iox.IsWouldBlock(err) {
			t.Fatal(err)
		}
		for _, c := range raw[:n] {
			if c.Res != 0 {
				t.Fatal(c.Res)
			}
		}
		retired += n
		return retired == len(raw)
	})
	// Exhaust ordinary names. A successful retry now has only the private one.
	var held []*uring.ExtSQE
	for ext := b.Ring().ExtSQE(); ext != nil; ext = b.Ring().ExtSQE() {
		held = append(held, ext)
	}
	defer func() {
		for _, ext := range held {
			b.Ring().PutExtSQE(ext)
		}
	}()
	tok, err := b.Submit(urex.CancelOp{})
	if err != nil || tok == 0 {
		t.Fatal(tok, err)
	}
	if err := s.Drain(); !iox.IsWouldBlock(err) {
		t.Fatal("zero-target control still owed", err)
	}
	reply := pollOne(t, b, tok)
	if reply.Value.Res != -int32(zcall.ENOENT) {
		t.Fatal(reply)
	}
	if err := s.Drain(); err != nil {
		t.Fatal(err)
	}
}
