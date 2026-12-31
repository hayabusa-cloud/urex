// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package roomview connects lobby membership to each player's spatial view.
package roomview

import (
	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/examples/scene"
	"code.hybscloud.com/urex/lobby"
)

type view = scene.View[lobby.Room, lobby.Membership]

// Sample a view on publication. Keep the answer for this exact seat, so a
// player who leaves and rejoins cannot finish an earlier comparison.
type sighting struct {
	seat lobby.Membership
	observation
}

type observation struct {
	revision uint64
	seesPeer bool
}

func sample(v *view, seat lobby.Membership, peer uint64) sighting {
	_, _, seen := v.Lookup(peer)
	return sighting{seat, observation{v.Position().Revision, seen}}
}

// The first publication at or beyond the requested revision settles this
// side. Passing the revision without sampling it makes the comparison fail.
type capture struct {
	seat     lobby.Membership
	revision uint64
	first    observation
}

func (c capture) Observe() observation { return c.first }

func (c capture) Step(s sighting) capture {
	if c.first.revision == 0 && s.seat == c.seat && s.revision >= c.revision {
		c.first = s.observation
	}
	return c
}

type comparison struct {
	mutual bool
	err    error
}

// The client asks about one positive revision in a shared world history.
func client(revision uint64) kont.Expr[comparison] {
	return sess.ExprSendThen(revision, sess.ExprRecvBind(sess.ExprCloseDone[comparison]))
}

type history = tempo.Product[capture, capture, sighting, observation, observation]
type samples = tempo.Pair[observation, observation]

type reader struct {
	history
	left, right cove.Decision
}

// The session owner supplies publications and current permissions between
// attempts. One skipped revision suffices to answer with a gap.
func (r *reader) server(a, b lobby.Membership) kont.Expr[struct{}] {
	return sess.ExprRecvBind(func(at uint64) kont.Expr[struct{}] {
		r.history = tempo.Both(capture{seat: a, revision: at}, capture{seat: b, revision: at})
		read := urex.AwaitObservationExpr(&r.history, func(v urex.ConnView[samples]) cove.Decision {
			left, right := v.Value.Left.revision, v.Value.Right.revision
			ready := cove.Hold
			if left > at || right > at || left == at && right == at {
				ready = cove.Permit
			}
			return ready.And(r.left).And(r.right)
		})
		return kont.ExprBind(read, func(pair samples) kont.Expr[struct{}] {
			answer := comparison{err: interest.ErrGap}
			if pair.Left.revision == at && pair.Right.revision == at {
				answer = comparison{mutual: pair.Left.seesPeer && pair.Right.seesPeer}
			}
			return sess.ExprSendThen(answer, sess.ExprCloseDone(struct{}{}))
		})
	})
}
