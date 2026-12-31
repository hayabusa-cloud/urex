// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package match defines a stop-and-wait room protocol independent of delivery.
// The application authenticates claims and refreshes access on each attempt.
package match

import (
	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/urex/dispatch"
	"code.hybscloud.com/urex/lobby"
)

// Access comes from the live binding. Never decode it from a request.
type Access struct {
	Session lobby.Session
	Allowed bool
}

// Body carries the arguments of a complete application request.
type Body struct {
	Sequence uint64
	Pool     uint32
	Target   lobby.Room
	Seat     lobby.Membership
}

func (b Body) request(op lobby.Operation) lobby.Request {
	return lobby.Request{Op: op, Sequence: b.Sequence, Pool: b.Pool, Target: b.Target, Seat: b.Seat}
}

// Protocol resolves a complete application request under the current grant.
type Protocol = dispatch.Table[Access, Body, lobby.Request]

var actions = [...]struct {
	op   lobby.Operation
	code uint16
	path string
}{
	{lobby.Fill, 0x2101, "/match/fill"},
	{lobby.Join, 0x2102, "/match/join"},
	{lobby.Leave, 0x2103, "/match/leave"},
	{lobby.Status, 0x2104, "/match/status"},
}

// Zero marks a name outside the wire vocabulary.
func namedOperation(name dispatch.Name) lobby.Operation {
	for _, a := range actions {
		if name == dispatch.Code(a.code) || name == dispatch.Path(a.path) {
			return a.op
		}
	}
	return 0
}

// New checks the session generation and grant supplied with each request.
func New() (*Protocol, error) {
	return NewGuarded(expr.Atom(func(a Access) bool { return a.Session.Generation != 0 && a.Allowed }))
}

// NewGuarded shares the binding's authorization rule across all room actions.
// The rule must check the live grant for the supplied context. Decode evaluates
// it after validating the message and resolving its exact name.
func NewGuarded[C any](grant expr.Req[C]) (*dispatch.Table[C, Body, lobby.Request], error) {
	r := dispatch.New[C, Body, lobby.Request](dispatch.Limits{PathBytes: maxPath, Depth: 2})
	g := r.Group()
	g.ReserveBits(0x2100, 8)
	g.ReservePath("/match")
	g.Require(grant)
	for _, a := range actions {
		g.Action(func(v cove.View[C, Body]) lobby.Request {
			return v.Value.request(a.op)
		}, dispatch.Code(a.code), dispatch.Path(a.path))
	}
	return r.Build()
}

// Pending is the client history for one outstanding request. A lost reply,
// a stale decision or a refused attempt leaves the original command pending.
type Pending struct {
	Session lobby.Session
	Request lobby.Request
	Answer  lobby.Decision
}

// Step accepts the first decision consistent with this session, sequence and
// operation. Start a fresh session after the final sequence. Discard pending
// state on retirement.
func (p Pending) Step(d lobby.Decision) Pending {
	if !p.Answer.Decided && d.Decided && d.Session == p.Session && d.Sequence == p.Request.Sequence &&
		p.Request.Valid() && validReply(d) && answers(p.Request, d) {
		p.Answer = d
	}
	return p
}

// Observe returns the answer. Decided is false while awaiting delivery.
func (p Pending) Observe() lobby.Decision { return p.Answer }

// validReply checks the envelope independently of the outstanding request.
func validReply(d lobby.Decision) bool {
	if d.Session.Generation == 0 {
		return false
	}
	if m := d.Membership; m != (lobby.Membership{}) {
		return d.Sequence != 0 && d.Decided && d.Result == lobby.OK &&
			m.Session == d.Session && m.Room.Generation != 0 && m.Generation != 0
	}
	if d.Sequence == 0 {
		return !d.Decided && (d.Result == lobby.OK || d.Result == lobby.Conflict || d.Result == lobby.StaleSession || d.Result == lobby.Invalid)
	}
	if d.Decided {
		return d.Result >= lobby.OK && d.Result <= lobby.PoolFull
	}
	return d.Result == lobby.Invalid || d.Result == lobby.StaleSession || d.Result == lobby.OutOfOrder || d.Result == lobby.Mismatch
}

// Only the client has the command needed to check a structurally valid decision.
func answers(q lobby.Request, d lobby.Decision) bool {
	switch d.Result {
	case lobby.Conflict, lobby.Ineligible:
		return q.Op == lobby.Join || q.Op == lobby.Fill
	case lobby.PoolFull:
		return q.Op == lobby.Fill
	case lobby.Unavailable:
		return q.Op != lobby.Status
	}
	m := d.Membership
	switch q.Op {
	case lobby.Join:
		return m.Room == q.Target
	case lobby.Fill:
		return m.Generation != 0 && m.Room.Pool == q.Pool
	case lobby.Leave:
		return q.Seat.Session == d.Session && m == (lobby.Membership{})
	case lobby.Status:
		return true
	}
	return false
}
