// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"os"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func newInternalTestBackend(t *testing.T) *Backend {
	t.Helper()

	opts := DefaultBackendOptions()
	opts.MaxCompletions = 16
	opts.Options = []func(*uring.Options){
		func(o *uring.Options) {
			o.LockedBufferMem = 1 << 18
		},
		func(o *uring.Options) {
			o.Entries = uring.EntriesPico
		},
		func(o *uring.Options) {
			o.NotifySucceed = false
			o.MultiIssuers = false
		},
	}

	b, err := NewBackend(opts)
	if err != nil {
		t.Skipf("NewBackend unavailable: %v", err)
	}
	t.Cleanup(func() { _ = b.Ring().Stop() })
	return b
}

func pollInternalCompletion(t *testing.T, b *Backend, tok takt.Token, operation string) Completion {
	t.Helper()

	completions := make([]Completion, 16)
	deadline := time.Now().Add(5 * time.Second)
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
	t.Fatalf("%s token %d not observed before deadline", operation, tok)
	return Completion{}
}

func exhaustBackendExtSQEs(t *testing.T, b *Backend) {
	t.Helper()

	var borrowed []*uring.ExtSQE
	for {
		ext := b.Ring().ExtSQE()
		if ext == nil {
			break
		}
		borrowed = append(borrowed, ext)
	}
	t.Cleanup(func() {
		for _, ext := range borrowed {
			b.Ring().PutExtSQE(ext)
		}
	})
	if len(borrowed) == 0 {
		t.Skip("extended SQE pool was already exhausted")
	}
}

type captureBackendOp struct {
	err error
	ext *uring.ExtSQE
	tok takt.Token
}

func (op *captureBackendOp) submit(_ *uring.Uring, ctx uring.SQEContext) error {
	op.ext = ctx.ExtSQE()
	op.tok = tokenFromContext(ctx)
	return op.err
}

type captureStreamOp struct {
	err error
	ext *uring.ExtSQE
	tok takt.Token
}

func (op *captureStreamOp) submitStream(_ *uring.Uring, ctx uring.SQEContext) error {
	op.ext = ctx.ExtSQE()
	op.tok = tokenFromContext(ctx)
	return op.err
}

func borrowReturnedExtSQE(t *testing.T, b *Backend) {
	t.Helper()

	ext := b.Ring().ExtSQE()
	if ext == nil {
		t.Fatal("ExtSQE pool should have an available entry after failed submission")
	}
	b.Ring().PutExtSQE(ext)
}

func TestBackendInternalSubmitBackendOpStoresTokenAndReleasesOnError(t *testing.T) {
	b := newInternalTestBackend(t)

	success := &captureBackendOp{}
	tok, err := b.submitBackendOp(success)
	if err != nil {
		t.Fatalf("submitBackendOp success path: %v", err)
	}
	if tok == 0 || success.tok != tok {
		t.Fatalf("token = (%d,%d), want matching nonzero tokens", tok, success.tok)
	}
	if success.ext == nil {
		t.Fatal("submitBackendOp should pass an extended SQE to the op")
	}
	if got := loadToken(success.ext); got != tok {
		t.Fatalf("stored token = %d, want %d", got, tok)
	}
	b.Ring().PutExtSQE(success.ext)

	errSentinel := errors.New("backend submit failed")
	failing := &captureBackendOp{err: errSentinel}
	if _, err := b.submitBackendOp(failing); !errors.Is(err, errSentinel) {
		t.Fatalf("submitBackendOp failing path err = %v, want %v", err, errSentinel)
	}
	borrowReturnedExtSQE(t, b)
}

func TestBackendInternalSubmitStreamOpStoresTokenAndReleasesOnError(t *testing.T) {
	b := newInternalTestBackend(t)

	success := &captureStreamOp{}
	tok, err := b.submitStreamOp(success)
	if err != nil {
		t.Fatalf("submitStreamOp success path: %v", err)
	}
	if tok == 0 || success.tok != tok {
		t.Fatalf("token = (%d,%d), want matching nonzero tokens", tok, success.tok)
	}
	if success.ext == nil {
		t.Fatal("submitStreamOp should pass an extended SQE to the op")
	}
	if got := loadToken(success.ext); got != tok {
		t.Fatalf("stored token = %d, want %d", got, tok)
	}
	b.Ring().PutExtSQE(success.ext)

	errSentinel := errors.New("stream submit failed")
	failing := &captureStreamOp{err: errSentinel}
	if _, err := b.submitStreamOp(failing); !errors.Is(err, errSentinel) {
		t.Fatalf("submitStreamOp failing path err = %v, want %v", err, errSentinel)
	}
	borrowReturnedExtSQE(t, b)
}

func TestBackendInternalSubmitPollNop(t *testing.T) {
	b := newInternalTestBackend(t)

	tok, err := b.Submit(NopOp{})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if tok == 0 {
		t.Fatal("Submit returned zero token")
	}

	c := pollInternalCompletion(t, b, tok, "nop")
	if c.Token != tok {
		t.Fatalf("completion token = %d, want %d", c.Token, tok)
	}
	if c.Err != nil {
		t.Fatalf("completion err = %v, want nil", c.Err)
	}
	value := c.Value
	if value.Res != 0 {
		t.Fatalf("completion result = %d, want 0", value.Res)
	}
}

func TestBackendSuccessfulWriteReturnsCompletion(t *testing.T) {
	readFile, writeFile, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = readFile.Close()
		_ = writeFile.Close()
	})

	b := newInternalTestBackend(t)
	if !b.Ring().NotifySucceed {
		t.Fatal("NewBackend must override caller NotifySucceed=false")
	}
	if !b.Ring().MultiIssuers {
		t.Fatal("NewBackend must override caller MultiIssuers=false")
	}

	buf := []byte("x")
	tok, err := b.Submit(WriteOp{FD: int32(writeFile.Fd()), Buf: buf})
	if err != nil {
		t.Fatalf("Submit WriteOp: %v", err)
	}
	c := pollInternalCompletion(t, b, tok, "write")
	if c.Err != nil {
		t.Fatalf("write completion err = %v, want nil", c.Err)
	}
	if got := c.Value.Res; got != int32(len(buf)) {
		t.Fatalf("write completion result = %d, want %d", c.Value.Res, len(buf))
	}

	got := make([]byte, len(buf))
	if _, err := readFile.Read(got); err != nil {
		t.Fatalf("Read pipe: %v", err)
	}
	if string(got) != string(buf) {
		t.Fatalf("pipe data = %q, want %q", got, buf)
	}
}

var backendCompletionSink Completion

func TestBackendInternalCompletionFromCQEHasNoValueBox(t *testing.T) {
	const tok = takt.Token(73)

	t.Run("scalar", func(t *testing.T) {
		ext := new(uring.ExtSQE)
		storeToken(ext, tok)
		cqe := uring.ExtCQE{
			Res:   4096,
			Flags: uring.IORING_CQE_F_MORE,
			Ext:   ext,
		}
		backend := &Backend{}

		allocs := testing.AllocsPerRun(1000, func() {
			backendCompletionSink = backend.completionFromCQE(&cqe)
		})
		if allocs != 0 {
			t.Fatalf("completionFromCQE allocations = %v, want 0", allocs)
		}
		value := backendCompletionSink.Value
		if value != (CQEResult{Res: 4096}) {
			t.Fatalf("Value = %#v, want %#v", value, CQEResult{Res: 4096})
		}
	})

	t.Run("selected buffer", func(t *testing.T) {
		ext := new(uring.ExtSQE)
		storeToken(ext, tok)
		uring.PackExtended(ext).WithBufGroup(29)
		cqe := uring.ExtCQE{
			Res: 8192,
			Flags: uring.IORING_CQE_F_MORE |
				uring.IORING_CQE_F_BUFFER |
				uring.IORING_CQE_F_BUF_MORE |
				(17 << uring.IORING_CQE_BUFFER_SHIFT),
			Ext: ext,
		}
		backend := &Backend{}

		allocs := testing.AllocsPerRun(1000, func() {
			backendCompletionSink = backend.completionFromCQE(&cqe)
		})
		if allocs != 0 {
			t.Fatalf("completionFromCQE allocations = %v, want 0", allocs)
		}
		value := backendCompletionSink.Value
		want := CQEResult{
			Res:        8192,
			HasBuffer:  true,
			BufID:      17,
			BufGroup:   29,
			BufferMore: true,
		}
		if value != want {
			t.Fatalf("Value = (%T,%#v), want %#v", backendCompletionSink.Value, backendCompletionSink.Value, want)
		}
	})

	t.Run("terminal error", func(t *testing.T) {
		backend := newInternalTestBackend(t)
		cqe := uring.ExtCQE{
			Res: -int32(zcall.EINVAL),
		}

		allocs := testing.AllocsPerRun(1000, func() {
			ext := backend.Ring().ExtSQE()
			if ext == nil {
				t.Fatal("ExtSQE pool exhausted during terminal completion")
			}
			storeToken(ext, tok)
			cqe.Ext = ext
			backendCompletionSink = backend.completionFromCQE(&cqe)
		})
		if allocs != 0 {
			t.Fatalf("completionFromCQE allocations = %v, want 0", allocs)
		}
		if !errors.Is(backendCompletionSink.Err, zcall.EINVAL) {
			t.Fatalf("completion error = %v, want EINVAL", backendCompletionSink.Err)
		}
		value := backendCompletionSink.Value
		if value.Res != -int32(zcall.EINVAL) {
			t.Fatalf("completion result = %d, want %d", value.Res, -int32(zcall.EINVAL))
		}
	})
}

func TestBackendInternalPollIdleAndClosed(t *testing.T) {
	b := newInternalTestBackend(t)
	completions := make([]Completion, 16)

	n, err := b.Poll(completions)
	if err != nil {
		t.Fatalf("idle Poll: %v", err)
	}
	if n != 0 {
		t.Fatalf("idle Poll returned %d completions, want 0", n)
	}

	if err := b.Ring().Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	n, err = b.Poll(completions)
	if n != 0 {
		t.Fatalf("closed Poll returned %d completions, want 0", n)
	}
	if !errors.Is(err, uring.ErrClosed) {
		t.Fatalf("closed Poll err = %v, want %v", err, uring.ErrClosed)
	}
}

func TestBackendInternalPollEmptyCompletionSlabIsNoop(t *testing.T) {
	b := &Backend{}

	n, err := b.Poll(nil)
	if err != nil {
		t.Fatalf("nil completion slab Poll err = %v, want nil", err)
	}
	if n != 0 {
		t.Fatalf("nil completion slab Poll returned %d completions, want 0", n)
	}

	n, err = b.Poll([]Completion{})
	if err != nil {
		t.Fatalf("empty completion slab Poll err = %v, want nil", err)
	}
	if n != 0 {
		t.Fatalf("empty completion slab Poll returned %d completions, want 0", n)
	}
}

func TestBackendInternalSubmitRejectsInvalidAndMultishotOps(t *testing.T) {
	b := &Backend{}

	type unknownOp struct{}
	if _, err := b.Submit(unknownOp{}); !errors.Is(err, uring.ErrInvalidParam) {
		t.Fatalf("unknown op err = %v, want %v", err, uring.ErrInvalidParam)
	}
	if _, err := b.Submit(AcceptMultiShotOp{ListenerFD: 7}); !errors.Is(err, takt.ErrUnsupportedMultishot) {
		t.Fatalf("accept multishot err = %v, want %v", err, takt.ErrUnsupportedMultishot)
	}
	if _, err := b.Submit(ReceiveMultiShotOp{FD: 8}); !errors.Is(err, takt.ErrUnsupportedMultishot) {
		t.Fatalf("receive multishot err = %v, want %v", err, takt.ErrUnsupportedMultishot)
	}
}

func TestBackendInternalSubmitWouldBlockWhenExtSQEPoolExhausted(t *testing.T) {
	b := newInternalTestBackend(t)
	exhaustBackendExtSQEs(t, b)

	if _, err := b.Submit(NopOp{}); !errors.Is(err, iox.ErrWouldBlock) {
		t.Fatalf("Submit after ExtSQE exhaustion err = %v, want %v", err, iox.ErrWouldBlock)
	}

	stream := streamBackendFor(b)
	if _, err := stream.Subscribe(ReceiveMultiShotOp{FD: 1}); !errors.Is(err, iox.ErrWouldBlock) {
		t.Fatalf("Subscribe after ExtSQE exhaustion err = %v, want %v", err, iox.ErrWouldBlock)
	}
}
