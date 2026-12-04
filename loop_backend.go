// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/zcall"
)

type missingRouteReply uint8

const (
	noMissingReply missingRouteReply = iota
	missingReplyReady
	nativePollDue
)

// LoopBackend adapts a typed [Backend] to the general [takt.Loop] interpreter.
// It materializes kont.Resumed values: int32 for ordinary results, CQEResult
// for selected-buffer results. This conversion can allocate one value box per
// completion. Use Backend.Poll directly when completion decoding must not
// allocate. While the loop owns one-shot replies, let it be their sole reader.
// A direct Backend.Poll can consume a pending reply and free its token for a
// different operation. To hand off polling, settle or transfer all earlier
// requests and stop polling through the former reader. Drive [StreamBackend.Poll]
// separately for stream events. Use [StreamBackend.CancelExpr] when the loop
// needs the result of a route cancellation.
//
// To support early loop disposal, wrap Submit to retain each accepted native
// token with its operands. Match terminal completions in the wrapper's Poll
// before returning the batch to the loop. Loop.Drain also counts work awaiting
// native admission.
type LoopBackend struct {
	backend     *Backend
	completions []Completion
	missing     missingRouteReply
}

var _ takt.Backend[*LoopBackend] = (*LoopBackend)(nil)

// NewLoopBackend creates an interpreter adapter with a reusable polling slab.
// The caller retains ownership of b and its ring; the adapter does not start
// or stop it. Construct the adapter once, before entering the execution loop.
func NewLoopBackend(b *Backend) *LoopBackend {
	return &LoopBackend{backend: b, completions: make([]Completion, len(b.cqes))}
}

// Submit offers a one-shot operation to [Backend]. A nonzero route missing
// from its own stream completes locally with -ENOENT. Token zero identifies
// that one outstanding local reply. Native tokens use extended SQE contexts.
func (b *LoopBackend) Submit(op kont.Operation) (takt.Token, error) {
	tok, err := b.backend.Submit(op)
	if err != takt.ErrUnknownSubscription {
		return tok, err
	}
	cancel, ok := op.(routeCancellation)
	if !ok || cancel.stream == nil || cancel.stream != b.backend.stream || cancel.id.IsZero() {
		return 0, err
	}
	if b.missing != noMissingReply {
		return 0, iox.ErrWouldBlock
	}
	b.missing = missingReplyReady
	return 0, nil
}

// Poll materializes typed completions for continuation interpretation. Values
// retained by a caller remain independent of later polls. Queue ownership,
// progress classification, and terminal resource retirement are those of
// [Backend.Poll].
func (b *LoopBackend) Poll(completions []takt.Completion) (int, error) {
	if b.missing != noMissingReply && len(completions) != 0 {
		if b.missing == missingReplyReady {
			b.missing = nativePollDue
			completions[0] = takt.Completion{Token: 0, Value: -int32(zcall.ENOENT), Err: zcall.Errno(zcall.ENOENT)}
			return 1, nil
		}
		// Give native replies a turn even with one output slot and repeated misses.
		b.missing = noMissingReply
	}
	n, err := b.backend.Poll(b.completions[:min(len(completions), len(b.completions))])
	for i := range n {
		c := b.completions[i]
		var value kont.Resumed
		if c.Value.HasBuffer {
			value = c.Value
		} else {
			value = c.Value.Res
		}
		completions[i] = takt.Completion{Token: c.Token, Value: value, Err: c.Err}
	}
	return n, err
}
