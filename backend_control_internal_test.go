// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

// Reap actual terminal CQEs before choosing the order in which their owners
// observe them. This keeps the test independent of host completion order.
func collectControlCQEs(t *testing.T, b *Backend, count int) map[takt.Token]uring.ExtCQE {
	t.Helper()
	events := make(map[takt.Token]uring.ExtCQE, count)
	deadline := time.Now().Add(2 * time.Second)
	for len(events) < count && time.Now().Before(deadline) {
		n, err := b.pollExtended(count - len(events))
		if err != nil {
			t.Fatal(err)
		}
		for _, cqe := range b.cqes[:n] {
			if cqe.Ext == nil || cqe.HasMore() {
				t.Fatal("expected an identified terminal completion")
			}
			events[loadToken(cqe.Ext)] = cqe
		}
	}
	if len(events) != count {
		t.Fatalf("received %d terminal completions, want %d", len(events), count)
	}
	return events
}

// Hold all currently free slots so later pool borrows witness exact returns.
func holdSpareContexts(t *testing.T, b *Backend) {
	t.Helper()
	for ext := b.ring.ExtSQE(); ext != nil; ext = b.ring.ExtSQE() {
		slot := ext
		t.Cleanup(func() { b.ring.PutExtSQE(slot) })
	}
}

func takeRecycled(t *testing.T, b *Backend, want ...*uring.ExtSQE) {
	t.Helper()
	if i := slices.Index(want, b.controlSQE); i >= 0 {
		if loadToken(b.controlSQE) != 0 {
			t.Fatal("settled private control still holds its name")
		}
		want = slices.Delete(want, i, i+1)
	}
	for ext := b.ring.ExtSQE(); ext != nil; ext = b.ring.ExtSQE() {
		slot := ext
		t.Cleanup(func() { b.ring.PutExtSQE(slot) })
		i := slices.Index(want, ext)
		if i < 0 {
			t.Fatal("the pool returned a context with an outstanding obligation")
		}
		want = slices.Delete(want, i, i+1)
	}
	if len(want) != 0 {
		t.Fatalf("%d settled contexts are missing from the pool", len(want))
	}
}

func TestPolledControlRetirement(t *testing.T) {
	for _, surface := range []string{"one-shot", "stream"} {
		for targetAt, order := range []string{"target-first", "target-between", "target-last"} {
			t.Run(surface+"/"+order, func(t *testing.T) {
				b := newInternalTestBackend(t)
				stream := streamBackendFor(b)
				var id takt.RouteID
				var target takt.Token
				var err error
				if surface == "stream" {
					id, err = stream.Subscribe(AcceptMultiShotOp{ListenerFD: -1})
					target = id.Token()
				} else {
					target, err = b.Submit(PollAddOp{FD: -1, Events: zcall.POLLIN})
				}
				if err != nil {
					t.Fatal(err)
				}
				first, err := b.Submit(CancelOp{Target: target})
				if err != nil {
					t.Fatal(err)
				}
				if surface == "stream" {
					err = stream.Cancel(id)
				} else {
					_, err = NewLoopBackend(b).Submit(&PollRemoveOp{Target: target})
				}
				if err != nil {
					t.Fatal(err)
				}
				events := collectControlCQEs(t, b, 3)
				targetCQE, firstCQE := events[target], events[first]
				var secondCQE uring.ExtCQE
				for token, event := range events {
					if token != target && token != first {
						secondCQE = event
					}
				}
				if targetCQE.Ext == nil || firstCQE.Ext == nil || secondCQE.Ext == nil {
					t.Fatal("missing target or control completion")
				}
				sequence := slices.Insert([]uring.ExtCQE{firstCQE, secondCQE}, targetAt, targetCQE)
				holdSpareContexts(t, b)
				if surface == "stream" {
					err = stream.Cancel(id)
				} else {
					_, err = b.Submit(CancelOp{Target: target})
				}
				if !errors.Is(err, iox.ErrWouldBlock) {
					t.Fatalf("full pool admission = %v", err)
				}

				var one [1]Completion
				var multi [1]takt.StreamCompletion[CQEResult]
				for i, event := range sequence {
					token := loadToken(event.Ext)
					owner := completionOneShot
					if surface == "stream" {
						switch event.Ext {
						case targetCQE.Ext:
							owner = completionStream
						case secondCQE.Ext:
							owner = completionStreamControl
						}
					}
					if got := loadCompletionOwner(event.Ext); got != owner {
						t.Fatalf("completion owner = %v, want %v", got, owner)
					}
					if owner == completionOneShot {
						b.oneShotPending.push(event)
						n, err := b.Poll(one[:])
						if n != 1 || err != nil || one[0].Token != token || one[0].Value.Res != event.Res {
							t.Fatalf("one-shot Poll = %d, %v, %+v", n, err, one[0])
						}
					} else {
						b.streamPending.push(event)
						n, err := stream.Poll(multi[:])
						if err != nil || owner == completionStreamControl && n != 0 ||
							owner == completionStream && (n != 1 || multi[0].More || multi[0].ID != id) {
							t.Fatalf("stream Poll = %d, %v, %+v", n, err, multi[0])
						}
						if owner == completionStream && !errors.Is(stream.Cancel(id), takt.ErrUnknownSubscription) {
							t.Fatal("terminal route still accepts cancellation")
						}
					}
					var returned []*uring.ExtSQE
					if token != target {
						returned = append(returned, event.Ext)
					}
					if i == len(sequence)-1 {
						returned = append(returned, targetCQE.Ext)
					}
					takeRecycled(t, b, returned...)
					if surface == "stream" && i >= targetAt {
						err := stream.Drain()
						if i == len(sequence)-1 && err != nil || i < len(sequence)-1 && !errors.Is(err, iox.ErrWouldBlock) {
							t.Fatalf("drain after event %d = %v", i, err)
						}
					}
				}
			})
		}
	}
}

func TestPolledControlCanItselfBeATarget(t *testing.T) {
	b := newInternalTestBackend(t)
	target, err := b.Submit(NopOp{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := b.Submit(CancelOp{Target: target})
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.Submit(CancelOp{Target: first})
	if err != nil {
		t.Fatal(err)
	}
	events := collectControlCQEs(t, b, 3)
	targetCQE, firstCQE, secondCQE := events[target], events[first], events[second]
	if targetCQE.Ext == nil || firstCQE.Ext == nil || secondCQE.Ext == nil {
		t.Fatal("missing target or control completion")
	}
	holdSpareContexts(t, b)
	b.completionFromCQE(&targetCQE)
	takeRecycled(t, b)
	b.completionFromCQE(&firstCQE)
	if b.controlSQE != firstCQE.Ext || loadToken(b.controlSQE) != first {
		t.Fatal("an outstanding control still names the private context")
	}
	takeRecycled(t, b, targetCQE.Ext)
	b.completionFromCQE(&secondCQE)
	takeRecycled(t, b, firstCQE.Ext, secondCQE.Ext)
}

func TestPolledControlRetentionAtEveryPrefix(t *testing.T) {
	// Six controls can name one target or form a chain of seven requests.
	// Deliver the targets of disjoint pairs first and their controls last.
	for _, tc := range []struct {
		name     string
		parents  [6]int
		order    [7]int
		matching int
	}{
		{"shared target", [6]int{}, [7]int{0, 2, 3, 4, 5, 6, 1}, 1},
		{"chain", [6]int{0, 1, 2, 3, 4, 5}, [7]int{1, 3, 5, 0, 6, 4, 2}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newInternalTestBackend(t)
			streamBackendFor(b)
			var tokens [7]takt.Token
			var err error
			tokens[0], err = b.Submit(NopOp{})
			if err != nil {
				t.Fatal(err)
			}
			for i, parent := range tc.parents {
				tokens[i+1], err = b.Submit(CancelOp{Target: tokens[parent]})
				if err != nil {
					t.Fatal(err)
				}
			}
			events := collectControlCQEs(t, b, len(tokens))
			holdSpareContexts(t, b)
			var done, returned [7]bool
			var one [1]Completion
			for step, index := range tc.order {
				b.oneShotPending.push(events[tokens[index]])
				if n, err := b.Poll(one[:]); n != 1 || err != nil || one[0].Token != tokens[index] {
					t.Fatalf("delivery %d: Poll = %d, %v, %+v", step+1, n, err, one[0])
				}
				done[index] = true
				var refs [7]int
				for i, parent := range tc.parents {
					if !done[i+1] {
						refs[parent]++
					}
				}
				var released []*uring.ExtSQE
				held := 0
				for i, token := range tokens {
					var saved *uring.ExtSQE
					if done[i] && refs[i] > 0 {
						saved = events[token].Ext
						held++
					} else if done[i] && !returned[i] {
						released = append(released, events[token].Ext)
						returned[i] = true
					}
					row, present := b.controlTargets[token]
					if present != (refs[i] > 0) || row.pending != refs[i] || row.terminal != saved {
						t.Fatalf("delivery %d, request %d: entry %v, refs %d, saved %p; want refs %d, saved %p",
							step+1, i, present, row.pending, row.terminal, refs[i], saved)
					}
				}
				takeRecycled(t, b, released...)
				if idle := loadToken(b.controlSQE) == 0; idle != returned[1] {
					t.Fatalf("delivery %d: private control idle = %v, want %v", step+1, idle, returned[1])
				}
				if want := min(tc.matching, step+1, len(tokens)-step-1); held != want {
					t.Fatalf("delivery %d: retained %d contexts, want %d", step+1, held, want)
				}
			}
		})
	}
}

func TestStreamDrainUsesNamedCancelResult(t *testing.T) {
	for _, targetFirst := range []bool{false, true} {
		name := "control first"
		if targetFirst {
			name = "target first"
		}
		t.Run(name, func(t *testing.T) {
			b := newInternalTestBackend(t)
			s := streamBackendFor(b)
			ln := testTCPListener(t)
			defer ln.Close()
			id, err := s.Subscribe(AcceptMultiShotOp{ListenerFD: ln.FD().Raw()})
			if err != nil {
				t.Fatal(err)
			}
			var ready [1]Completion
			if n, err := b.Poll(ready[:]); n != 0 || err != nil {
				t.Fatal(n, err)
			}
			// A poll removal does not own the accept operation. Its failure
			// must leave that live route eligible for real cancellation.
			wrong, err := b.Submit(PollRemoveOp{Target: id.Token()})
			if err != nil {
				t.Fatal(err)
			}
			if c := pollInternalCompletion(t, b, wrong, "poll removal"); c.Value.Res >= 0 {
				t.Fatal(c)
			}
			if r, live := s.routes.Load(id.Token()); !live || r.cancelled {
				t.Fatal("failed removal suppressed cancellation")
			}
			control, err := s.SubmitCancel(id)
			if err != nil {
				t.Fatal(err)
			}
			all := collectControlCQEs(t, b, 2)
			target, cancel := all[id.Token()], all[control]
			var event takt.StreamCompletion[CQEResult]
			deliverTarget := func() {
				if !s.writeStreamCompletion(&event, &target) || event.ID != id || event.More || !errors.Is(event.EventErr, zcall.Errno(zcall.ECANCELED)) {
					t.Fatal(event)
				}
			}
			if targetFirst {
				deliverTarget()
			}
			if e := s.Drain(); !iox.IsWouldBlock(e) || b.controlTargets[id.Token()].pending != 1 {
				t.Fatal("pending named cancellation", e)
			}
			if reply := b.completionFromCQE(&cancel); reply.Token != control || reply.Err != nil || reply.Value.Res != 0 {
				t.Fatal(reply)
			}
			if !targetFirst {
				if e := s.Drain(); !iox.IsWouldBlock(e) || len(b.controlTargets) != 0 {
					t.Fatal("drain repeated a successful cancellation", e)
				}
				deliverTarget()
			}
			if err := s.Drain(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Exercise the decoder's retry/error branches with a controlled result on a
// real control CQE. Keep the real target terminal pending until the final poll.
func TestStreamDrainRetriesControlErrors(t *testing.T) {
	for _, code := range []zcall.Errno{zcall.EAGAIN, zcall.EINVAL} {
		t.Run(code.Error(), func(t *testing.T) {
			b := newInternalTestBackend(t)
			s := streamBackendFor(b)
			id, err := s.Subscribe(AcceptMultiShotOp{ListenerFD: -1})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Cancel(id); err != nil {
				t.Fatal(err)
			}
			events := collectControlCQEs(t, b, 2)
			target := events[id.Token()]
			for tok, control := range events {
				if tok == id.Token() {
					continue
				}
				control.Res = -int32(code)
				s.releaseControlCQE(&control)
			}
			if code != zcall.EAGAIN {
				if err := s.Drain(); !errors.Is(err, code) {
					t.Fatal("hard control error", err)
				}
			}
			if err := s.Drain(); !iox.IsWouldBlock(err) {
				t.Fatal("retry", err)
			}
			retry := collectControlCQEs(t, b, 1)
			for _, c := range retry {
				s.releaseControlCQE(&c)
			}
			var out takt.StreamCompletion[CQEResult]
			if !s.writeStreamCompletion(&out, &target) || out.ID != id || out.More {
				t.Fatal(out)
			}
			if err := s.Drain(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
