// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func backendNopExpr() kont.Expr[int32] {
	return kont.ExprSuspend[int32](&kont.EffectFrame[kont.Erased]{
		Operation: urex.NopOp{},
		Resume: func(v kont.Erased) kont.Erased {
			return v.(int32)
		},
		Next: kont.ReturnFrame{},
	})
}

func newTestBackend(t *testing.T) *urex.Backend {
	t.Helper()
	opts := urex.DefaultBackendOptions()
	opts.MaxCompletions = 16
	opts.Options = []func(*uring.Options){
		func(o *uring.Options) {
			o.LockedBufferMem = 1 << 18
		},
		func(o *uring.Options) {
			o.Entries = uring.EntriesPico
		},
	}
	b, err := urex.NewBackend(opts)
	if err != nil {
		t.Skipf("NewBackend unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = b.Ring().Stop()
	})
	return b
}

func pollOne(t *testing.T, b *urex.Backend, tok takt.Token) urex.Completion {
	t.Helper()
	completions := make([]urex.Completion, 16)
	deadline := time.Now().Add(2 * time.Second)
	bo := iox.Backoff{}
	for time.Now().Before(deadline) {
		n, err := b.Poll(completions)
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
		for i := range n {
			if completions[i].Token == tok {
				return completions[i]
			}
		}
		bo.Wait()
	}
	t.Fatalf("token %d not found before deadline", tok)
	return urex.Completion{}
}

func TestBackendSubmitNop(t *testing.T) {
	b := newTestBackend(t)

	tok, err := b.Submit(urex.NopOp{})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if tok == 0 {
		t.Fatal("Submit returned zero token")
	}
}

func TestBackendSubmitPollNop(t *testing.T) {
	b := newTestBackend(t)

	tok, err := b.Submit(urex.NopOp{})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	c := pollOne(t, b, tok)
	if c.Err != nil {
		t.Errorf("Nop completion error: %v", c.Err)
	}
	res := c.Value.Res
	if res != 0 {
		t.Errorf("Nop res = %d, want 0", res)
	}
}

func TestBackendCompletionBatchAcrossWrap(t *testing.T) {
	b := newTestBackend(t)
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer pair[0].Close()
	defer pair[1].Close()

	// Leave the head at the final physical slot of the fresh ring.
	for range b.Ring().Features.CQEntries - 1 {
		tok, err := b.Submit(urex.NopOp{})
		if err != nil {
			t.Fatal(err)
		}
		if c := pollOne(t, b, tok); c.Err != nil {
			t.Fatal(c.Err)
		}
	}
	data := []byte("send")
	sent, err := b.Submit(urex.SendOp{FD: int32(pair[0].FD().Raw()), Buf: data})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := b.Submit(urex.CloseOp{FD: -1})
	if err != nil {
		t.Fatal(err)
	}
	var batch [2]urex.Completion
	waitForQueuedCQEs(t, b.Ring(), len(batch))
	if n, err := b.Poll(batch[:]); err != nil || n != len(batch) {
		t.Fatalf("Poll returned %d completions, err %v", n, err)
	}
	runtime.KeepAlive(data)
	want := map[takt.Token]int32{sent: int32(len(data)), failed: -int32(zcall.EBADF)}
	for _, c := range batch {
		res, ok := want[c.Token]
		if !ok || c.Value.Res != res || (c.Err != nil) != (res < 0) {
			t.Fatalf("unexpected completion %+v, remaining %v", c, want)
		}
		delete(want, c.Token)
	}
}

func TestBackendDefaultOptions(t *testing.T) {
	opts := urex.DefaultBackendOptions()
	if opts.MaxCompletions != 2048 {
		t.Errorf("MaxCompletions = %d, want 2048", opts.MaxCompletions)
	}
}

func TestBackendRejectsInvalidRingOptions(t *testing.T) {
	opts := urex.DefaultBackendOptions()
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = 0 }}
	if b, err := urex.NewBackend(opts); b != nil || !errors.Is(err, urex.ErrInvalidParam) {
		t.Fatalf("NewBackend with zero entries = %v, %v", b, err)
	}
	if s, err := urex.NewStreamBackend(opts); s != nil || !errors.Is(err, urex.ErrInvalidParam) {
		t.Fatalf("NewStreamBackend with zero entries = %v, %v", s, err)
	}
}

func TestBackendSubmitUnknownOpReturnsError(t *testing.T) {
	b := newTestBackend(t)

	type unknownOp struct{}
	_, err := b.Submit(unknownOp{})
	if err == nil {
		t.Fatal("Submit unknown op should return error")
	}
}

func TestBackendSubmitRejectsMultishotOps(t *testing.T) {
	b := &urex.Backend{}

	if tok, err := b.Submit(urex.AcceptMultiShotOp{ListenerFD: 7}); tok != 0 || !errors.Is(err, takt.ErrUnsupportedMultishot) {
		t.Fatalf("submit multishot accept = %d, %v, want 0, ErrUnsupportedMultishot", tok, err)
	}
	if tok, err := b.Submit(urex.ReceiveMultiShotOp{FD: 8}); tok != 0 || !errors.Is(err, takt.ErrUnsupportedMultishot) {
		t.Fatalf("submit multishot receive = %d, %v, want 0, ErrUnsupportedMultishot", tok, err)
	}
}

func TestStreamBackendReceiveAfterRefusal(t *testing.T) {
	s := drainStream(t, 1)
	defer s.Ring().Stop()
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer pair[0].Close()
	defer pair[1].Close()

	op := urex.ReceiveMultiShotOp{FD: pair[0].FD().Raw()}
	func() {
		ring := s.Ring()
		for ext := ring.ExtSQE(); ext != nil; ext = ring.ExtSQE() {
			defer ring.PutExtSQE(ext)
		}
		if id, err := s.Subscribe(op); !id.IsZero() || err != iox.ErrWouldBlock {
			t.Fatalf("subscribe without a request slot = %v, %v", id, err)
		}
	}()
	id, err := s.Subscribe(op)
	if err != nil || id.IsZero() {
		t.Fatalf("subscribe with buffer selection = %v, %v", id, err)
	}
	if err := pair[1].Close(); err != nil {
		t.Fatal(err)
	}
	waitForQueuedCQEs(t, s.Ring(), 1)
	if n, err := s.Poll(nil); n != 0 || err != nil {
		t.Fatalf("empty poll with EOF queued = %d, %v", n, err)
	}
	var out [1]takt.StreamCompletion[urex.CQEResult]
	if n, err := s.Poll(out[:]); n != 1 || err != nil {
		t.Fatalf("poll for EOF = %d, %v", n, err)
	}
	c := out[0]
	if c.ID != id || c.More || !c.HasValue || c.Value.Res != 0 || c.EventErr != nil {
		t.Fatalf("terminal receive for %v = %+v", id, c)
	}
	if err := s.Drain(); err != nil {
		t.Fatal(err)
	}
	if err := s.Ring().Stop(); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Poll(out[:]); n != 0 || !errors.Is(err, uring.ErrClosed) {
		t.Fatalf("poll after ring stop = %d, %v, want 0, ErrClosed", n, err)
	}
}

func TestBackendPollEmpty(t *testing.T) {
	b := newTestBackend(t)

	completions := make([]urex.Completion, 16)
	n, err := b.Poll(completions)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if n != 0 {
		t.Errorf("Poll returned %d completions, want 0", n)
	}
}

func TestBackendPollClosedRingReturnsWaitError(t *testing.T) {
	b := newTestBackend(t)
	if err := b.Ring().Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	completions := make([]urex.Completion, 16)
	n, err := b.Poll(completions)
	if n != 0 {
		t.Fatalf("Poll returned %d completions, want 0", n)
	}
	if !errors.Is(err, uring.ErrClosed) {
		t.Fatalf("Poll err = %v, want %v", err, uring.ErrClosed)
	}
}

func TestBackendIntegratesWithTaktLoop(t *testing.T) {
	b := newTestBackend(t)
	l := takt.NewLoop[*urex.LoopBackend, int32](urex.NewLoopBackend(b), 1024, takt.WithMaxCompletions(16))

	result, done, err := l.SubmitExpr(backendNopExpr())
	if err != nil {
		t.Fatalf("SubmitExpr: %v", err)
	}
	if done {
		t.Fatalf("SubmitExpr done = %v, want false with result %d", done, result)
	}
	if l.Pending() != 1 {
		t.Fatalf("pending = %d, want 1", l.Pending())
	}

	results, err := l.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results len = %d, want 1", len(results))
	}
	if results[0] != 0 {
		t.Fatalf("result = %d, want 0", results[0])
	}
	if l.Pending() != 0 {
		t.Fatalf("pending = %d, want 0", l.Pending())
	}
}

func TestBackendTaktLoopReturnsPollError(t *testing.T) {
	b := newTestBackend(t)
	l := takt.NewLoop[*urex.LoopBackend, int32](urex.NewLoopBackend(b), 1024, takt.WithMaxCompletions(16))
	defer l.Drain()

	if _, done, err := l.SubmitExpr(backendNopExpr()); err != nil {
		t.Fatalf("SubmitExpr: %v", err)
	} else if done {
		t.Fatal("SubmitExpr should leave the nop pending")
	}
	// Local admission no longer submits immediately. Settle the native NOP
	// before closing its ring; the following idle poll exercises service failure.
	if _, err := l.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if err := b.Ring().Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	results, err := l.Poll()
	if len(results) != 0 {
		t.Fatalf("results len = %d, want 0", len(results))
	}
	if !errors.Is(err, uring.ErrClosed) {
		t.Fatalf("Poll err = %v, want %v", err, uring.ErrClosed)
	}
	if l.Pending() != 0 {
		t.Fatalf("pending = %d, want 0 (drained on fatal)", l.Pending())
	}
	if !errors.Is(l.Failed(), uring.ErrClosed) {
		t.Fatalf("Failed() = %v, want %v", l.Failed(), uring.ErrClosed)
	}
}

func TestBackendRing(t *testing.T) {
	b := newTestBackend(t)

	if b.Ring() == nil {
		t.Fatal("Ring returned nil")
	}
}

func TestBackendTokensUniqueWhileLive(t *testing.T) {
	b := newTestBackend(t)

	tok1, err := b.Submit(urex.NopOp{})
	if err != nil {
		t.Fatalf("Submit 1: %v", err)
	}
	tok2, err := b.Submit(urex.NopOp{})
	if err != nil {
		t.Fatalf("Submit 2: %v", err)
	}
	if tok1 == 0 || tok2 == 0 {
		t.Fatalf("tokens = %d, %d; want non-zero", tok1, tok2)
	}
	if tok1 == tok2 {
		t.Fatalf("live tokens aliased: %d", tok1)
	}
}

func TestBackendCancelOpCancelsByReturnedToken(t *testing.T) {
	b := newTestBackend(t)

	target, err := b.Submit(urex.TimeoutOp{Duration: 5 * time.Second})
	if err != nil {
		t.Fatalf("Submit timeout: %v", err)
	}
	cancel, err := b.Submit(urex.CancelOp{Target: target})
	if err != nil {
		t.Fatalf("Submit cancel: %v", err)
	}

	completions := make([]urex.Completion, 16)
	deadline := time.Now().Add(2 * time.Second)
	bo := iox.Backoff{}
	seenCancel := false
	seenTarget := false
	for time.Now().Before(deadline) && (!seenCancel || !seenTarget) {
		n, err := b.Poll(completions)
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
		for i := range n {
			c := completions[i]
			switch c.Token {
			case cancel:
				if c.Err != nil {
					t.Fatalf("cancel completion err = %v, want nil", c.Err)
				}
				seenCancel = true
			case target:
				if !errors.Is(c.Err, zcall.ECANCELED) {
					t.Fatalf("target completion err = %v, want %v", c.Err, zcall.ECANCELED)
				}
				value := c.Value
				if value.Res != -int32(zcall.ECANCELED) {
					t.Fatalf("target completion result = %d, want %d", value.Res, -int32(zcall.ECANCELED))
				}
				seenTarget = true
			}
		}
		if !seenCancel || !seenTarget {
			bo.Wait()
		}
	}
	if !seenCancel {
		t.Fatal("cancel completion not observed")
	}
	if !seenTarget {
		t.Fatal("target cancellation completion not observed")
	}
}

func TestBackendPollRemoveOpRemovesByReturnedToken(t *testing.T) {
	b := newTestBackend(t)

	var fds [2]int32
	errno := zcall.Pipe2(&fds, zcall.O_NONBLOCK|zcall.O_CLOEXEC)
	if errno != 0 {
		t.Fatalf("Pipe2: %v", zcall.Errno(errno))
	}
	readFD, writeFD := uintptr(fds[0]), uintptr(fds[1])
	t.Cleanup(func() {
		zcall.Close(readFD)
		zcall.Close(writeFD)
	})

	target, err := b.Submit(urex.PollAddOp{FD: int32(readFD), Events: uring.EPOLLIN})
	if err != nil {
		t.Fatalf("Submit poll add: %v", err)
	}
	if _, err := b.Ring().Wait(nil); err != nil {
		t.Fatalf("Wait(nil): %v", err)
	}

	remove, err := b.Submit(urex.PollRemoveOp{Target: target})
	if err != nil {
		t.Fatalf("Submit poll remove: %v", err)
	}

	completions := make([]urex.Completion, 16)
	deadline := time.Now().Add(2 * time.Second)
	bo := iox.Backoff{}
	seenRemove := false
	seenTarget := false
	for time.Now().Before(deadline) && (!seenRemove || !seenTarget) {
		n, err := b.Poll(completions)
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
		for i := range n {
			c := completions[i]
			switch c.Token {
			case remove:
				if c.Err != nil {
					t.Fatalf("remove completion err = %v, want nil", c.Err)
				}
				seenRemove = true
			case target:
				if !errors.Is(c.Err, zcall.ECANCELED) {
					t.Fatalf("target completion err = %v, want %v", c.Err, zcall.ECANCELED)
				}
				seenTarget = true
			}
		}
		if !seenRemove || !seenTarget {
			bo.Wait()
		}
	}
	if !seenRemove {
		t.Fatal("poll remove completion not observed")
	}
	if !seenTarget {
		t.Fatal("target poll cancellation completion not observed")
	}
}

// loopReadOwner is the sole one-shot reader. Its single slot keeps an
// accepted read's backing reachable across loop disposal.
type loopReadOwner struct {
	adapter *urex.LoopBackend
	token   takt.Token
	buffer  []byte
}

func (o *loopReadOwner) Submit(op kont.Operation) (takt.Token, error) {
	read, ok := op.(urex.ReadOp)
	if !ok {
		return 0, urex.ErrInvalidParam
	}
	if o.token != 0 {
		return 0, iox.ErrWouldBlock
	}
	tok, err := o.adapter.Submit(op)
	if err == nil {
		o.token, o.buffer = tok, read.Buf
	}
	return tok, err
}

func (o *loopReadOwner) observe(token takt.Token) {
	if token == o.token {
		o.token, o.buffer = 0, nil
	}
}

func (o *loopReadOwner) Poll(out []takt.Completion) (int, error) {
	n, err := o.adapter.Poll(out)
	for _, c := range out[:n] {
		o.observe(c.Token)
	}
	return n, err
}

func TestLoopBackendDrainKeepsNativeRead(t *testing.T) {
	for _, phase := range []string{"deferred", "in-flight", "completed"} {
		t.Run(phase, func(t *testing.T) {
			b := newTestBackend(t)
			pair, err := sock.UnixSocketPair()
			if err != nil {
				t.Fatal(err)
			}
			defer pair[0].Close()
			defer pair[1].Close()
			if err := pair[0].FD().SetNonblock(false); err != nil {
				t.Fatal(err)
			}
			if phase == "deferred" {
				ring := b.Ring()
				for ext := ring.ExtSQE(); ext != nil; ext = ring.ExtSQE() {
					defer ring.PutExtSQE(ext)
				}
			}

			owner := &loopReadOwner{adapter: urex.NewLoopBackend(b)}
			l := takt.NewLoop[*loopReadOwner, int32](owner, 1, takt.WithMaxCompletions(1))
			defer l.Drain()
			var buf [1]byte
			resumed := false
			read := kont.ExprSuspend[int32](&kont.EffectFrame[kont.Erased]{
				Operation: urex.ReadOp{FD: int32(pair[0].FD().Raw()), Buf: buf[:]},
				Resume: func(v kont.Erased) kont.Erased {
					resumed = true
					return v.(int32)
				},
				Next: kont.ReturnFrame{},
			})
			if _, done, err := l.SubmitExpr(read); done || err != nil {
				t.Fatal(done, err)
			}
			retry := backendNopExpr()
			if _, _, err := l.SubmitExpr(retry); err != urex.ErrWouldBlock {
				t.Fatalf("full loop: %v", err)
			}
			if got, err := l.Poll(); len(got) != 0 || err != nil || l.Pending() != 1 || l.Ready() {
				t.Fatal("unexpected loop state after offer", got, err, l.Pending(), l.Ready())
			}

			if phase != "completed" {
				if n := l.Drain(); n != 1 || l.Pending() != 0 || l.Failed() != takt.ErrDisposed {
					t.Fatal("unexpected loop state after drain", n, l.Pending(), l.Failed())
				}
			}
			if n, err := pair[1].Write([]byte{0x73}); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			if phase == "deferred" {
				if owner.token != 0 || owner.buffer != nil || resumed {
					t.Fatal("refused read retained or resumed")
				}
				if err := pair[0].FD().SetNonblock(true); err != nil {
					t.Fatal(err)
				}
				var unread [1]byte
				if n, err := pair[0].Read(unread[:]); n != 1 || err != nil || unread[0] != 0x73 {
					t.Fatal("peer byte was not available", n, err, unread)
				}
				return
			}
			if owner.token == 0 || len(owner.buffer) != 1 || &owner.buffer[0] != &buf[0] {
				t.Fatal("accepted read lost its token or buffer")
			}
			if phase == "completed" {
				got, err := l.Run()
				if err != nil || len(got) != 1 || got[0] != 1 || !resumed || buf[0] != 0x73 {
					t.Fatal("live loop read", got, err, resumed, buf)
				}
				if n := l.Drain(); n != 0 || owner.token != 0 || owner.buffer != nil {
					t.Fatal("completed read retained", n, owner.token)
				}
				return
			}

			c := pollOne(t, b, owner.token)
			owner.observe(c.Token)
			if c.Err != nil || c.Value.Res != 1 || buf[0] != 0x73 || resumed || owner.buffer != nil {
				t.Fatal("read after handoff", c, buf, resumed)
			}
			fresh := takt.NewLoop[*urex.LoopBackend, int32](owner.adapter, 1, takt.WithMaxCompletions(1))
			defer fresh.Drain()
			if _, done, err := fresh.SubmitExpr(retry); done || err != nil {
				t.Fatal(done, err)
			}
			got, err := fresh.Run()
			if err != nil || len(got) != 1 || got[0] != 0 {
				t.Fatal(got, err)
			}
		})
	}
}
