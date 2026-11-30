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
// all calls on one event-loop goroutine.
// If callers use the one-shot Backend returned by Backend, they must drive both
// Poll methods so each bounded cross-surface completion queue can drain.
type StreamBackend struct {
	backend     *Backend
	routes      *tokenRouteTable[streamRoute]
	generations *tokenRouteTable[uint64]
	drainErr    zcall.Errno
}

// The table key supplies the token half of the RouteID.
type streamRoute struct {
	generation uint64
	cancelled  bool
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
	if b.stream != nil {
		return b.stream
	}
	b.oneShotPending = newExtCQEQueue(len(b.cqes))
	// A poller exhausts its own pending queue before reaping for the other.
	// The two FIFO headers have independent cursors and share the same slots.
	b.streamPending = b.oneShotPending
	b.stream = &StreamBackend{
		backend:     b,
		routes:      newTokenRouteTable[streamRoute](),
		generations: newTokenRouteTable[uint64](),
	}
	return b.stream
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
	b.routes.Store(tok, streamRoute{generation: id.Generation()})
	return id, nil
}

func (b *StreamBackend) nextRouteID(tok takt.Token) takt.RouteID {
	if b.routes == nil {
		b.routes = newTokenRouteTable[streamRoute]()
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
// [takt.StreamCompletion.EventErr]. A nonnegative result or a selected buffer
// sets HasValue. A receive error with a selected buffer carries both the
// [CQEResult] needed to manage the buffer and EventErr. Unknown stream CQEs are
// skipped as stale. A terminal context returns to the pool once the owner has
// also consumed any controls naming it. One-shot CQEs are retained for
// [Backend.Poll]. ErrWouldBlock can report that Backend.Poll must drain its
// bounded queue before more CQEs can be reaped.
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
// The route stays live until its terminal CQE. Poll consumes cancellation
// completions internally, even when the route's final event arrives first.
// Use [StreamBackend.SubmitCancel] for a separately observable control reply.
func (b *StreamBackend) Cancel(id takt.RouteID) error {
	_, err := b.submitCancel(id, completionStreamControl)
	return err
}

// SubmitCancel requests cancellation of the current route generation. On
// success [Backend.Poll] delivers the control's own result under the returned
// token. Continue [StreamBackend.Poll] through the target's terminal event.
// The two completions can arrive in either order.
func (b *StreamBackend) SubmitCancel(id takt.RouteID) (takt.Token, error) {
	return b.submitCancel(id, completionOneShot)
}

type routeCancellation struct {
	kont.Phantom[int32]
	stream *StreamBackend
	id     takt.RouteID
}

// CancelExpr constructs a named cancellation for a [takt.Loop] driving this
// stream's [LoopBackend]. The loop checks the generation when it offers the
// operation. A live route resumes with the native control result. A nonzero
// ID already absent from this stream resumes with -ENOENT. A zero ID or an
// expression offered to a different backend fails submission. Drive
// [StreamBackend.Poll] for the target's separate terminal event.
func (b *StreamBackend) CancelExpr(id takt.RouteID) kont.Expr[int32] {
	return kont.ExprPerform(routeCancellation{stream: b, id: id})
}

func (b *StreamBackend) submitCancel(id takt.RouteID, owner completionOwner) (takt.Token, error) {
	tok := id.Token()
	route, ok := b.routes.Load(tok)
	if !ok || id.IsZero() || route.generation != id.Generation() {
		return 0, takt.ErrUnknownSubscription
	}
	return submitPolledControl(b.backend, CancelOp{Target: tok}, owner)
}

// Drain requests cancellation of remaining stream routes after the caller
// seals admission. It returns nil when all stream terminals and all accepted
// token-addressed controls on this backend have been consumed. While work
// remains it returns [iox.ErrWouldBlock]. Drive both poll surfaces, handle
// every result and call Drain again. A cancellation error leaves a live route
// available for retry. Drain can follow takt.SubscriptionLoop.Drain.
//
// Drain never polls. The caller separately settles ordinary one-shot work,
// raw ring operations and acquired fds or buffers before stopping the ring.
func (b *StreamBackend) Drain() error {
	if b.routes.Len() == 0 {
		b.drainErr = 0
		if len(b.backend.controlTargets) == 0 {
			return nil
		}
		return iox.ErrWouldBlock
	}
	if err := b.drainErr; err != 0 {
		b.drainErr = 0
		return err
	}
	var err error
	b.routes.ForEach(func(tok takt.Token, route streamRoute) bool {
		if !route.cancelled && b.backend.controlTargets[tok].pending == 0 {
			err = b.Cancel(takt.NewRouteID(tok, route.generation))
		}
		return err == nil
	})
	if err != nil {
		return err
	}
	return iox.ErrWouldBlock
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
	route, ok := b.routes.Load(tok)
	if ok {
		*dst = streamCompletionFromCQE(takt.NewRouteID(tok, route.generation), cqe)
	}
	if !cqe.HasMore() {
		b.routes.Delete(tok)
		b.backend.retirePolledContext(cqe)
	}
	return ok
}

func (b *StreamBackend) releaseControlCQE(cqe *uring.ExtCQE) {
	if !cqe.HasMore() {
		b.backend.retirePolledContext(cqe)
	}
}

// A successful control leaves only the target terminal to collect. The
// outstanding-control ledger holds the target's name across this observation.
func (b *StreamBackend) observeCancel(target takt.Token, res int32, anonymous bool) {
	if res < 0 && !anonymous {
		return
	}
	route, live := b.routes.Load(target)
	if !live || route.cancelled {
		return
	}
	switch {
	case res >= 0 || res == -int32(zcall.ENOENT) || res == -int32(zcall.EALREADY):
		route.cancelled = true
		b.routes.Store(target, route)
	case res != -int32(zcall.EAGAIN) && b.drainErr == 0:
		b.drainErr = zcall.Errno(-res)
	}
}

func streamCompletionFromCQE(id takt.RouteID, cqe *uring.ExtCQE) takt.StreamCompletion[CQEResult] {
	completion := takt.StreamCompletion[CQEResult]{
		ID:   id,
		More: cqe.HasMore(),
	}
	if cqe.Res >= 0 || cqe.HasBuffer() {
		completion.Value = cqeResult(cqe)
		completion.HasValue = true
	}
	if cqe.Res < 0 {
		_, completion.EventErr = decodeResult(cqe)
	}
	return completion
}
