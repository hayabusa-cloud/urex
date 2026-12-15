// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package main

import (
	"errors"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex"
)

// End and the received prefix are independent observations on the same stream.
type inputEvent struct {
	value byte
	end   bool
}

type requestPrefix struct {
	bytes  [2]byte
	length uint8 // three denotes any overlong input
}

func (p requestPrefix) Observe() requestPrefix { return p }
func (p requestPrefix) Step(e inputEvent) requestPrefix {
	if e.end {
		return p
	}
	if p.length >= 2 {
		return requestPrefix{length: 3}
	}
	p.bytes[p.length] = e.value
	p.length++
	return p
}

type inputEnded bool

func (s inputEnded) Observe() bool                { return bool(s) }
func (s inputEnded) Step(e inputEvent) inputEnded { return s || inputEnded(e.end) }

type requestHistory = tempo.Product[requestPrefix, inputEnded, inputEvent, requestPrefix, bool]

func observeBytes(h requestHistory, data []byte) requestHistory {
	// Any three bytes already distinguish an overlong request, for every prior prefix.
	for _, b := range data[:min(len(data), 3)] {
		h = h.Step(inputEvent{value: b})
	}
	return h
}

type pendingReply = kont.Suspension[*urex.Receipt]

// This server issues one write. Its operation and result slot stay with
// the owner until the suspension is discarded or the receipt is returned.
type wireReply struct {
	kont.Phantom[*urex.Receipt]
	body    [2]byte
	receipt urex.Receipt
}

func (r *wireReply) prepareReply(h requestHistory) *pendingReply {
	input := h.Observe()
	if !input.Right || input.Left.length != 2 {
		return nil
	}
	front := sess.ExprSendThen(input.Left.bytes, sess.ExprRecvBind(sess.ExprCloseDone[[2]byte]))
	worker := sess.ExprRecvBind(func(q [2]byte) kont.Expr[struct{}] {
		q[1] = ^q[1]
		return sess.ExprSendThen(q, sess.ExprCloseDone(struct{}{}))
	})
	r.body, _ = sess.RunExpr(front, worker)
	_, pending := takt.Step(kont.ExprPerform(r))
	return pending
}

type replyWriter struct {
	stream   *urex.ByteStream
	endpoint urex.Endpoint
}

func (w *replyWriter) Dispatch(op kont.Operation) (kont.Resumed, error) {
	reply := op.(*wireReply)
	d, err := w.stream.Borrow(w.endpoint, len(reply.body))
	if err != nil {
		return nil, err
	}
	copy(d.Bytes(0), reply.body[:])
	r, err := d.Commit(len(reply.body))
	if err != nil {
		return nil, errors.Join(err, d.Abort())
	}
	reply.receipt, err = w.stream.TrySend(w.endpoint, r)
	if err != nil {
		return nil, errors.Join(err, r.Return())
	}
	return &reply.receipt, nil
}

// Return the receipt on acceptance. Otherwise the caller still owns
// the suspension and must check the current grant before any retry.
func (w *replyWriter) offer(policy *urex.Policy[bool], pending *pendingReply) (*urex.Receipt, *pendingReply, error) {
	grant, live := policy.Local(w.endpoint)
	if !live {
		return nil, pending, urex.ErrClosed
	}
	view, allowed := cove.CheckSuspensionExpr(*grant, pending, cove.ExprAtom(func(g bool) bool { return g }))
	if !allowed {
		return nil, pending, nil
	}
	receipt, next, err := takt.AdvanceSuspension(w, view)
	return receipt, next.Suspension, err
}
