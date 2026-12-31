// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex

import (
	"errors"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/step"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/tempo"
)

// AwaitObservation suspends a [SessionHandler] or [SessionMiddleware] role
// until it can read an owner-maintained [tempo.Residual]. The peer exchanges
// session messages as usual. This operation consumes no peer message.
//
// After the connection guard passes, each attempt observes *history once.
// decide receives the suspended connection context and that observation.
// [cove.Permit] delivers the same value to the original role if it is
// still live when decide returns. [cove.Hold] and unknown decisions
// retain the operation and context for a fresh attempt. [cove.Reject] follows
// the handler's guard rejection policy. Permission covers this read alone.
// Use a session guard for requirements that also apply to later operations.
// To publish a proposed event on permission, use [AwaitTransition].
//
// Keep history and decide non-nil. Update *history on the event loop owner
// between attempts. Keep observations safe to copy and decide nonblocking.
// Updating history alone does not schedule a retry. Use [SessionWaker] or
// arrange a subsequent data or written event. If a decision or its value
// can change, skipping an attempt can change the answer.
func AwaitObservation[R tempo.Residual[R, E, O], E, O any](history *R, decide cove.Cmd[ConnContext, O, cove.Decision]) kont.Eff[O] {
	return kont.Perform(newObservation(history, decide))
}

// AwaitObservationExpr is the [kont.Expr] form of [AwaitObservation].
// The same ownership and retry rules apply.
func AwaitObservationExpr[R tempo.Residual[R, E, O], E, O any](history *R, decide cove.Cmd[ConnContext, O, cove.Decision]) kont.Expr[O] {
	return kont.ExprPerform(newObservation(history, decide))
}

// AwaitTransition proposes one event to an owner-maintained [tempo.Residual].
// Each attempt computes next := (*history).Step(event) from the current state
// and asks decide about next.Observe(). On [cove.Permit], if the original
// role and connection are live, the owner stores next before resuming the role
// with that same observation. A later block or discard leaves the change in place.
//
// A hold, unknown decision, rejection or retirement publishes nothing.
// The guard and wake rules of [AwaitObservation] apply. The event must be
// stable while pending. Keep Step and Observe pure. Serialize writes to
// *history on the event loop owner, including during callbacks. In particular,
// decide must not update *history or reenter another writer to it.
func AwaitTransition[R tempo.Residual[R, E, O], E, O any](history *R, event E, decide cove.Cmd[ConnContext, O, cove.Decision]) kont.Eff[O] {
	return kont.Perform(transitionOp[R, E, O]{newObservation(history, decide), event})
}

// AwaitTransitionExpr is the [kont.Expr] form of [AwaitTransition].
// The same ownership and retry rules apply.
func AwaitTransitionExpr[R tempo.Residual[R, E, O], E, O any](history *R, event E, decide cove.Cmd[ConnContext, O, cove.Decision]) kont.Expr[O] {
	return kont.ExprPerform(transitionOp[R, E, O]{newObservation(history, decide), event})
}

type observationOp[R tempo.Residual[R, E, O], E, O any] struct {
	kont.Phantom[O]
	history *R
	decide  cove.Cmd[ConnContext, O, cove.Decision]
}

func newObservation[R tempo.Residual[R, E, O], E, O any](history *R, decide cove.Cmd[ConnContext, O, cove.Decision]) observationOp[R, E, O] {
	if history == nil || decide == nil {
		panic("urex: missing observation history or decision")
	}
	return observationOp[R, E, O]{history: history, decide: decide}
}

type transitionOp[R tempo.Residual[R, E, O], E, O any] struct {
	observationOp[R, E, O]
	event E
}

type localSessionOp interface {
	dispatchLocal(sessionReader) (kont.Resumed, error)
}

var errReadRejected = errors.New("urex: session observation rejected")

func (op observationOp[R, E, O]) dispatchLocal(d sessionReader) (kont.Resumed, error) {
	return op.approve(d, (*op.history).Observe())
}

func (op transitionOp[R, E, O]) dispatchLocal(d sessionReader) (kont.Resumed, error) {
	next := (*op.history).Step(op.event)
	value, err := op.approve(d, next.Observe())
	if err == nil {
		*op.history = next
	}
	return value, err
}

func (op observationOp[R, E, O]) approve(d sessionReader, sample O) (kont.Resumed, error) {
	value, decision := cove.ApplyWhen(Observe(d.ctx, sample), op.decide, cove.ExtractCmd[ConnContext, O])
	// The decision can retire this role. Check before publishing a
	// successor, delivering a result or parking the operation for retry.
	if !d.turn.live() {
		return nil, ErrClosed
	}
	switch decision {
	case cove.Permit:
		return value, nil
	case cove.Reject:
		return nil, errReadRejected
	default:
		return nil, iox.ErrWouldBlock
	}
}

type sessionReader struct {
	turn sessionDispatch
	ctx  ConnContext
}

func (d sessionReader) Dispatch(op kont.Operation) (kont.Resumed, error) {
	return op.(localSessionOp).dispatchLocal(d)
}

func (ss *sessionState) attempt(turn sessionDispatch) (ConnSuspensionView, error) {
	if _, local := ss.sv.Op().(localSessionOp); local {
		// Keep the initial session on the stack until it actually parks.
		reader := sessionReader{turn, ss.sv.Ask()}
		_, next, err := takt.AdvanceSuspension(reader, ss.sv)
		return next, err
	}
	_, next, err := sess.Advance(ss.driver, ss.sv.Extract())
	return step.Observe(ss.sv.Ask(), next), err
}
