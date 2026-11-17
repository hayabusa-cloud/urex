// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

// Backend is the typed one-shot io_uring backend. Poll returns completion
// evidence by value without boxing. Use [NewLoopBackend] to adapt it to the
// general [takt.Loop] interpreter; lifecycle, handler policy, and connection
// orchestration stay in [Runtime].
//
// Backend is intentionally NOT a [takt.Dispatcher]: io_uring is a proactor,
// so every operation must round-trip through the ring. There is no
// synchronous shortcut that a Dispatcher would exercise. Callers drive one-shot
// operations through Submit/Poll or [NewLoopBackend], route-indexed multishot
// operations through [StreamBackend], or connection-oriented work through
// [Runtime]. Runtime shares the same backend-owned ring but polls Extended CQEs
// directly because connection-oriented handler routing needs raw CQE result and
// flag facts before reducing them to [Completion] values.
//
// Backend is not safe for concurrent use. Serialize submission, polling, and
// ring lifecycle on one event-loop goroutine, including use through LoopBackend
// or StreamBackend. The ring's MultiIssuers setting supports Go task migration;
// it does not synchronize this backend's completion slab or pending queues.
type Backend struct {
	ring             *uring.Uring
	cqes             []uring.ExtCQE
	oneShotPending   extCQEQueue
	streamPending    extCQEQueue
	mixedPollingMode bool
}

// defaultMaxCompletions keeps the default ExtCQE slab at 32 KiB.
const defaultMaxCompletions = 2048

// BackendOptions configures a [Backend].
type BackendOptions struct {
	// MaxCompletions is the maximum CQEs polled per tick.
	MaxCompletions int

	// Options are passed through to uring.New. NewBackend copies this slice and
	// forces NotifySucceed and MultiIssuers after applying caller options because
	// every accepted token requires a visible terminal CQE and backend goroutines
	// are not pinned to one Linux task.
	Options []func(*uring.Options)
}

// DefaultBackendOptions returns options for polling up to 2048 completions.
func DefaultBackendOptions() BackendOptions {
	return BackendOptions{
		MaxCompletions: defaultMaxCompletions,
	}
}

// NewBackend creates a Backend with the given options and starts its
// underlying ring internally. Callers that construct Backend directly own that
// ring and must stop it with b.Ring().Stop when finished.
func NewBackend(opts BackendOptions) (*Backend, error) {
	options := make([]func(*uring.Options), 0, len(opts.Options)+1)
	options = append(options, opts.Options...)
	options = append(options, backendRequireRingContract)

	ring, err := uring.New(options...)
	if err != nil {
		return nil, err
	}

	if err := ring.Start(); err != nil {
		return nil, err
	}

	maxC := opts.MaxCompletions
	if maxC < 1 {
		maxC = defaultMaxCompletions
	}

	return &Backend{
		ring: ring,
		cqes: make([]uring.ExtCQE, maxC),
	}, nil
}

func backendRequireRingContract(opt *uring.Options) {
	opt.NotifySucceed = true
	opt.MultiIssuers = true
}

// Ring returns the underlying Uring instance for advanced use. Direct Backend
// callers own this ring's lifetime and must stop it when finished; Runtime
// callers should use [Runtime.Stop] instead.
func (b *Backend) Ring() *uring.Uring {
	return b.ring
}

// pollExtended waits for Extended-mode CQEs into the backend-owned slab and
// normalizes idle ErrWouldBlock into (0, nil). Runtime uses this raw completion
// path when it must route CQEs by token while still observing CQE result/flag
// facts directly.
func (b *Backend) pollExtended(limit int) (int, error) {
	if limit < 0 || limit > len(b.cqes) {
		limit = len(b.cqes)
	}
	if limit == 0 {
		return 0, nil
	}

	n, err := b.ring.WaitExtended(b.cqes[:limit])
	if err != nil {
		if iox.IsWouldBlock(err) {
			return 0, nil
		}
		return 0, err
	}
	return n, nil
}

// Submit encodes a one-shot backend-supported operation into an io_uring SQE
// and submits it. Returns a correlation token for matching completions. Under
// [takt.Loop] the token remains affine: terminal completion or fatal loop
// teardown consumes it. The returned token is the exact kernel user_data value
// for the submitted SQE, so [CancelOp] can target it directly.
//
// Multishot operations are rejected with [takt.ErrUnsupportedMultishot] because
// generic [takt.Loop] has no route/cancel carrier for same-token successor
// completions. Use [StreamBackend] for route-indexed multishot operations.
func (b *Backend) Submit(op kont.Operation) (takt.Token, error) {
	if _, ok := op.(streamOp); ok {
		return 0, takt.ErrUnsupportedMultishot
	}
	so, ok := op.(backendOp)
	if !ok {
		return 0, uring.ErrInvalidParam
	}
	return b.submitBackendOp(so)
}

func (b *Backend) submitBackendOp(op backendOp) (takt.Token, error) {
	return submitBackendOpConcrete(b, op)
}

func submitBackendOpConcrete[O backendOp](b *Backend, op O) (takt.Token, error) {
	return submitBackendOpOwned(b, op, completionOneShot)
}

func submitBackendOpOwned[O backendOp](b *Backend, op O, owner completionOwner) (takt.Token, error) {
	ext := b.ring.ExtSQE()
	if ext == nil {
		return 0, iox.ErrWouldBlock
	}

	ctx := uring.PackExtended(ext)
	tok := tokenFromContext(ctx)
	storeToken(ext, tok)
	storeCompletionOwner(ext, owner)

	if err := op.submit(b.ring, ctx); err != nil {
		b.ring.PutExtSQE(ext)
		return 0, err
	}
	return tok, nil
}

func (b *Backend) submitStreamOp(op streamOp) (takt.Token, error) {
	return submitStreamOpConcrete(b, op)
}

func submitStreamOpConcrete[O streamOp](b *Backend, op O) (takt.Token, error) {
	ext := b.ring.ExtSQE()
	if ext == nil {
		return 0, iox.ErrWouldBlock
	}

	ctx := uring.PackExtended(ext)
	tok := tokenFromContext(ctx)
	storeToken(ext, tok)
	storeCompletionOwner(ext, completionStream)

	if err := op.submitStream(b.ring, ctx); err != nil {
		b.ring.PutExtSQE(ext)
		return 0, err
	}
	return tok, nil
}

// Poll retrieves ready completions as typed [Completion] values.
// Idle polls return (0, nil); underlying wait failures are returned. When this
// Backend is obtained from [StreamBackend.Backend], Poll and
// [StreamBackend.Poll] must both be driven serially. Each surface preserves
// completions owned by the other in a bounded queue; ErrWouldBlock means that
// the other surface must drain its queue before this surface can reap safely.
// Poll returns queued one-shot completions before attempting another ring wait.
//
// CQEs without an ExtSQE have no correlation token and are skipped. The
// returned count includes only token-bearing completions. Completion.Value
// always contains [CQEResult], including negative raw results when Err is
// non-nil. Runtime consumes raw CQEs internally for connection routing.
func (b *Backend) Poll(completions []Completion) (int, error) {
	if len(completions) == 0 {
		return 0, nil
	}

	out := b.drainOneShotPending(completions)
	if out > 0 {
		return out, nil
	}

	limit := min(len(b.cqes), len(completions)-out)
	if b.mixedPollingMode {
		limit = min(limit, b.streamPending.free())
		if limit == 0 {
			return 0, iox.ErrWouldBlock
		}
	}

	n, err := b.pollExtended(limit)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return out, nil
	}

	for i := range n {
		cqe := &b.cqes[i]
		if cqe.Ext == nil {
			// Orphan CQE: no token correlation. Skip without occupying
			// a slot in the caller's completion slab.
			continue
		}
		if b.mixedPollingMode && loadCompletionOwner(cqe.Ext) != completionOneShot {
			b.streamPending.push(*cqe)
			continue
		}
		completions[out] = b.completionFromCQE(cqe)
		out++
	}
	return out, nil
}

func (b *Backend) enableMixedPolling() {
	if b.mixedPollingMode {
		return
	}
	capacity := len(b.cqes)
	b.oneShotPending = newExtCQEQueue(capacity)
	b.streamPending = newExtCQEQueue(capacity)
	b.mixedPollingMode = true
}

func (b *Backend) drainOneShotPending(completions []Completion) int {
	out := 0
	for out < len(completions) {
		cqe, ok := b.oneShotPending.pop()
		if !ok {
			break
		}
		completions[out] = b.completionFromCQE(&cqe)
		out++
	}
	return out
}

func (b *Backend) completionFromCQE(cqe *uring.ExtCQE) Completion {
	_, err := decodeResult(cqe)
	tok := loadToken(cqe.Ext)
	completion := Completion{Token: tok, Value: cqeResult(cqe), Err: err}
	if !cqe.HasMore() {
		b.ring.PutExtSQE(cqe.Ext)
	}
	return completion
}
