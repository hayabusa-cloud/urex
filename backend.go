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
	ring           *uring.Uring
	cqes           []uring.ExtCQE
	oneShotPending extCQEQueue
	streamPending  extCQEQueue
	stream         *StreamBackend
	controlTargets map[takt.Token]controlTargetHold
	controlSQE     *uring.ExtSQE
}

type controlTargetHold struct {
	pending  int
	terminal *uring.ExtSQE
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
// for the submitted SQE. The backend can reuse that value once it has polled
// the target's terminal completion and every accepted [CancelOp] or
// [PollRemoveOp] completion naming it.
// These controls share one additional request context on this backend. The
// first can start even when quiet targets occupy every ordinary context.
// Submission queue pressure still returns [iox.ErrWouldBlock].
//
// Multishot operations are rejected with [takt.ErrUnsupportedMultishot] because
// generic [takt.Loop] has no route/cancel carrier for same-token successor
// completions. Use [StreamBackend] for route-indexed multishot operations.
func (b *Backend) Submit(op kont.Operation) (takt.Token, error) {
	switch op := op.(type) {
	case streamOp:
		return 0, takt.ErrUnsupportedMultishot
	case backendOp[uring.SQEContext]:
		return submitBackendOpOwned(b, op, completionOneShot)
	case backendOp[controlContext]:
		return submitPolledControl(b, op, completionOneShot)
	case routeCancellation:
		if b.stream == nil || op.stream != b.stream {
			return 0, takt.ErrUnknownSubscription
		}
		return b.stream.SubmitCancel(op.id)
	default:
		return 0, uring.ErrInvalidParam
	}
}

// A private extended context needs no pool sidecar for these two token-only
// operations. Keep it rooted and reuse it only after its last incoming claim.
func submitPolledControl[O backendOp[controlContext]](b *Backend, op O, owner completionOwner) (takt.Token, error) {
	if b.controlSQE == nil {
		b.controlSQE = new(uring.ExtSQE)
	}
	ext := b.controlSQE
	if loadToken(ext) != 0 {
		return submitBackendOpOwned(b, op, owner)
	}
	ctx := uring.PackExtended(ext)
	if err := op.submit(b.ring, controlContext(ctx)); err != nil {
		*ext = uring.ExtSQE{}
		return 0, err
	}
	tok := tokenFromContext(ctx)
	storeToken(ext, tok)
	storeCompletionOwner(ext, owner)
	b.retainControlTarget(ext)
	return tok, nil
}

// Runtime consumes raw CQEs and manages target identity in its own route table.
func submitBackendOpConcrete[C submissionContext, O backendOp[C]](b *Backend, op O) (takt.Token, error) {
	ctx, err := submitBackendSQE(b, op, completionOneShot)
	return tokenFromContext(ctx), err
}

func submitBackendOpOwned[C submissionContext, O backendOp[C]](b *Backend, op O, owner completionOwner) (takt.Token, error) {
	ctx, err := submitBackendSQE(b, op, owner)
	if err == nil {
		b.retainControlTarget(ctx.ExtSQE())
	}
	return tokenFromContext(ctx), err
}

func submitBackendSQE[C submissionContext, O backendOp[C]](b *Backend, op O, owner completionOwner) (uring.SQEContext, error) {
	ext := b.ring.ExtSQE()
	if ext == nil {
		return 0, iox.ErrWouldBlock
	}

	ctx := uring.PackExtended(ext)
	storeToken(ext, tokenFromContext(ctx))
	storeCompletionOwner(ext, owner)

	if err := op.submit(b.ring, C(ctx)); err != nil {
		b.ring.PutExtSQE(ext)
		return 0, err
	}
	return ctx, nil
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
// A later Submit can reuse any token retired in this batch. If handlers can
// submit work, match the whole batch to its request owners before calling them.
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
	if b.stream != nil {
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
		if b.stream != nil && loadCompletionOwner(cqe.Ext) != completionOneShot {
			b.streamPending.push(*cqe)
			continue
		}
		completions[out] = b.completionFromCQE(cqe)
		out++
	}
	return out, nil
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
		b.retirePolledContext(cqe)
	}
	return completion
}

// The retained SQE contains the numeric user_data named by the accepted
// control. Only controls admitted through these poll surfaces borrow a token.
func (b *Backend) retainControlTarget(ext *uring.ExtSQE) {
	sqe := uring.ViewExtSQE(ext)
	if op := sqe.Opcode(); op != uring.IORING_OP_ASYNC_CANCEL && op != uring.IORING_OP_POLL_REMOVE {
		return
	}
	target := takt.Token(sqe.Addr())
	if b.controlTargets == nil {
		b.controlTargets = make(map[takt.Token]controlTargetHold)
	}
	hold := b.controlTargets[target]
	hold.pending++
	b.controlTargets[target] = hold
	ext.UserData[trackedControlOffset] = 1
}

func (b *Backend) releaseControlTarget(target takt.Token) {
	hold := b.controlTargets[target]
	hold.pending--
	if hold.pending != 0 {
		b.controlTargets[target] = hold
		return
	}
	delete(b.controlTargets, target)
	if hold.terminal != nil {
		b.returnPolledContext(hold.terminal)
	}
}

func (b *Backend) returnPolledContext(ext *uring.ExtSQE) {
	if ext == b.controlSQE {
		*ext = uring.ExtSQE{}
		return
	}
	b.ring.PutExtSQE(ext)
}

// Discharge a control's outgoing reference first. Its own context can in turn
// be the target of another control. No caller-supplied token is dereferenced.
func (b *Backend) retirePolledContext(cqe *uring.ExtCQE) {
	ext := cqe.Ext
	if len(b.controlTargets) != 0 {
		if ext.UserData[trackedControlOffset] != 0 {
			target := takt.Token(uring.ViewExtSQE(ext).Addr())
			if b.stream != nil {
				b.stream.observeCancel(target, cqe.Res, loadCompletionOwner(ext) == completionStreamControl)
			}
			b.releaseControlTarget(target)
		}
		tok := loadToken(ext)
		if hold, ok := b.controlTargets[tok]; ok {
			hold.terminal = ext
			b.controlTargets[tok] = hold
			return
		}
		b.returnPolledContext(ext)
		return
	}
	b.ring.PutExtSQE(ext)
}
