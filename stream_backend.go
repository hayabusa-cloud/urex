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
	"code.hybscloud.com/zcall"
)

// StreamBackend is the route-indexed multishot counterpart to [Backend].
// It implements `takt.SubscriptionBackend[*StreamBackend, CQEResult]` over io_uring
// multishot operations. Each route is identified by the backend token plus a
// generation, so a token reused after terminal completion cannot alias a prior
// live route. Live routes and generation counters are stored in internally
// sharded token tables owned by the event-loop goroutine.
//
// StreamBackend is not safe for concurrent use. Callers must serialize
// Subscribe, Poll, Cancel, Ring, and Backend calls on one event-loop goroutine.
// If callers use the one-shot Backend returned by Backend, they must drive both
// Poll methods so each bounded cross-surface completion queue can drain.
type StreamBackend struct {
	backend     *Backend
	routes      *tokenRouteTable[takt.RouteID]
	generations *tokenRouteTable[uint64]
}

var _ takt.SubscriptionBackend[*StreamBackend, CQEResult] = (*StreamBackend)(nil)

// NewStreamBackend creates a route-indexed backend for multishot operations.
// The underlying ring is created and started with the same options accepted by
// [NewBackend]. Callers that construct StreamBackend directly own the
// underlying ring and must stop it with b.Ring().Stop when finished.
func NewStreamBackend(opts BackendOptions) (*StreamBackend, error) {
	b, err := NewBackend(opts)
	if err != nil {
		return nil, err
	}
	return streamBackendFor(b), nil
}

func streamBackendFor(b *Backend) *StreamBackend {
	b.enableMixedPolling()
	return &StreamBackend{
		backend:     b,
		routes:      newTokenRouteTable[takt.RouteID](),
		generations: newTokenRouteTable[uint64](),
	}
}

// Backend returns the underlying one-shot backend that owns the ring. Callers
// that submit one-shot work through it must serialize and drive both Backend
// and StreamBackend Poll methods; neither poll surface consumes or discards
// completions owned by the other.
func (b *StreamBackend) Backend() *Backend {
	return b.backend
}

// Ring returns the underlying Uring instance for advanced use. Direct
// StreamBackend callers own this ring's lifetime and must stop it when
// finished; Runtime callers should use [Runtime.Stop] instead.
func (b *StreamBackend) Ring() *uring.Uring {
	return b.backend.Ring()
}

// Subscribe starts a multishot operation and returns its route identity.
// Non-multishot operations are rejected with [uring.ErrInvalidParam].
func (b *StreamBackend) Subscribe(op kont.Operation) (takt.RouteID, error) {
	so, ok := op.(streamOp)
	if !ok {
		return takt.RouteID{}, uring.ErrInvalidParam
	}
	tok, err := b.backend.submitStreamOp(so)
	if err != nil {
		return takt.RouteID{}, err
	}
	id := b.nextRouteID(tok)
	b.routes.Store(tok, id)
	return id, nil
}

func (b *StreamBackend) nextRouteID(tok takt.Token) takt.RouteID {
	if b.routes == nil {
		b.routes = newTokenRouteTable[takt.RouteID]()
	}
	if b.generations == nil {
		b.generations = newTokenRouteTable[uint64]()
	}
	gen, _ := b.generations.Load(tok)
	gen++
	if gen == 0 {
		gen = 1
	}
	b.generations.Store(tok, gen)
	return takt.NewRouteID(tok, gen)
}

// Poll writes ready route-indexed stream completions into completions.
// Poll-level errors report wait failures; per-route CQE errors are carried by
// [takt.StreamCompletion.EventErr]. Successful events carry [CQEResult], which
// preserves raw result and selected-buffer identity. Unknown stream CQEs are
// skipped as stale; terminal unknown CQEs still return their ExtSQE to the
// pool. One-shot CQEs are retained for [Backend.Poll]. ErrWouldBlock can report
// that Backend.Poll must drain its bounded queue before more CQEs can be reaped.
// Poll returns queued stream completions before attempting another ring wait.
func (b *StreamBackend) Poll(completions []takt.StreamCompletion[CQEResult]) (int, error) {
	if len(completions) == 0 {
		return 0, nil
	}

	out := b.drainStreamPending(completions)
	if out > 0 {
		return out, nil
	}
	limit := min(len(b.backend.cqes), len(completions)-out, b.backend.oneShotPending.free())
	if limit == 0 {
		return 0, iox.ErrWouldBlock
	}

	n, err := b.backend.pollExtended(limit)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return out, nil
	}

	for i := range n {
		cqe := &b.backend.cqes[i]
		if cqe.Ext == nil {
			continue
		}
		switch loadCompletionOwner(cqe.Ext) {
		case completionOneShot:
			b.backend.oneShotPending.push(*cqe)
		case completionStreamControl:
			b.releaseControlCQE(cqe)
		case completionStream:
			if b.writeStreamCompletion(&completions[out], cqe) {
				out++
			}
		default:
			continue
		}
	}
	return out, nil
}

// Cancel requests async cancellation of a live route.
// The route stays live until a terminal CQE retires it.
func (b *StreamBackend) Cancel(id takt.RouteID) error {
	if id.IsZero() {
		return takt.ErrUnknownSubscription
	}
	current, ok := b.routes.Load(id.Token())
	if !ok || current != id {
		return takt.ErrUnknownSubscription
	}
	_, err := submitBackendOpOwned(b.backend, CancelOp{Target: id.Token()}, completionStreamControl)
	return err
}

func (b *StreamBackend) drainStreamPending(completions []takt.StreamCompletion[CQEResult]) int {
	out := 0
	for out < len(completions) {
		cqe, ok := b.backend.streamPending.pop()
		if !ok {
			break
		}
		if loadCompletionOwner(cqe.Ext) == completionStreamControl {
			b.releaseControlCQE(&cqe)
			continue
		}
		if b.writeStreamCompletion(&completions[out], &cqe) {
			out++
		}
	}
	return out
}

func (b *StreamBackend) writeStreamCompletion(dst *takt.StreamCompletion[CQEResult], cqe *uring.ExtCQE) bool {
	tok := loadToken(cqe.Ext)
	id, ok := b.routes.Load(tok)
	if !ok {
		if !cqe.HasMore() {
			b.backend.ring.PutExtSQE(cqe.Ext)
		}
		return false
	}
	*dst = streamCompletionFromCQE(id, cqe)
	if !cqe.HasMore() {
		b.routes.Delete(tok)
		b.backend.ring.PutExtSQE(cqe.Ext)
	}
	return true
}

func (b *StreamBackend) releaseControlCQE(cqe *uring.ExtCQE) {
	if !cqe.HasMore() {
		b.backend.ring.PutExtSQE(cqe.Ext)
	}
}

func streamCompletionFromCQE(id takt.RouteID, cqe *uring.ExtCQE) takt.StreamCompletion[CQEResult] {
	completion := takt.StreamCompletion[CQEResult]{
		ID:   id,
		More: cqe.HasMore(),
	}
	if cqe.Res >= 0 {
		completion.Value = cqeResult(cqe)
		completion.HasValue = true
		return completion
	}
	errno := zcall.Errno(-cqe.Res)
	if errno == zcall.EAGAIN {
		completion.EventErr = iox.ErrWouldBlock
	} else {
		completion.EventErr = errno
	}
	return completion
}
