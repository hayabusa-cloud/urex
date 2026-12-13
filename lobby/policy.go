// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import (
	"math"
	"slices"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/tempo"
)

// Candidate describes a room before placement. Occupied is zero for a
// prospective incarnation. Available excludes seats that ran out of generations.
type Candidate struct {
	Player    Player
	Room      Room
	Occupied  uint32
	Available uint32
}

// Policy handles one owner's placement queries and committed changes.
// The zero value admits everyone and fills the fullest open room first.
// Callbacks must be bounded, nonblocking and non-reentrant. Queries must
// be pure with stable answers for one decision. Replays skip all callbacks.
type Policy struct {
	// Eligible applies to unseated players on Join and Fill. Nil grants all.
	Eligible cove.Req[Candidate]

	// Cost ranks eligible rooms for Fill. Return the candidate's price
	// capped at the ceiling in View.Value. It starts at math.MaxUint64
	// and falls with each better offer. Ties keep the earlier room.
	// Live rooms precede creation. Nil gives every room cost zero.
	Cost cove.Cmd[Candidate, uint64, uint64]

	// Changed observes each roster change once, including retirement.
	Changed func(Change)
}

// Middleware wraps a policy at setup. Preserve the downstream handlers
// for unrelated events. Forward each change once and in order.
type Middleware func(next Policy) Policy

// Require checks a candidate before downstream requirements. A nil check
// grants all. The first failure denies the room without evaluating any costs.
func Require(check cove.Req[Candidate]) Middleware {
	return func(next Policy) Policy {
		if check == nil {
			return next
		}
		if next.Eligible == nil {
			next.Eligible = check
		} else {
			next.Eligible = cove.All(check, next.Eligible)
		}
		return next
	}
}

// Prefer adds a cost when Fill compares eligible rooms. Lower totals win,
// then higher occupancy, then lower slot. A nil cost adds zero. Costs run
// in declaration order until the sum reaches the best price so far or
// math.MaxUint64. A zero total ends the search. The first grant needs
// no price if no later room can compete.
func Prefer(cost func(Candidate) uint64) Middleware {
	return func(next Policy) Policy {
		if cost == nil {
			return next
		}
		inner := next.Cost
		next.Cost = func(v cove.View[Candidate, uint64]) uint64 {
			n := cost(v.Ctx)
			if n >= v.Value {
				return v.Value
			}
			if inner == nil {
				return n
			}
			return n + inner(cove.Replace(v, v.Value-n))
		}
		return next
	}
}

type answer interface {
	respond(Candidate, kont.Operation) (kont.Resumed, bool)
}

// Clause handles at most one operation per candidate query. Construct
// it with [Handle] or [History]. The zero value matches nothing.
type Clause struct{ install func(*Policy) answer }

// Handle answers the next operation if it has type O. Use a concrete
// operation type. The reply sees the candidate and operation by value.
// The reply function must be non-nil. The owner keeps the continuation.
func Handle[O kont.Op[O, A], A any](reply func(cove.View[Candidate, O]) A) Clause {
	return Clause{func(*Policy) answer { return responder[O, A](reply) }}
}

// Keep the typed reply until an expression needs kont's dynamic dispatch.
type responder[O kont.Op[O, A], A any] func(cove.View[Candidate, O]) A

func (reply responder[O, A]) respond(c Candidate, op kont.Operation) (kont.Resumed, bool) {
	q, ok := op.(O)
	if !ok {
		return nil, false
	}
	return reply(cove.Observe(c, q)), true
}

// History answers kont.Ask[O] from an independent residual per installation.
// It steps on every committed Change, even when the rule skipped this clause.
// The initial state must satisfy the purity and copyability laws of tempo.Residual.
func History[S tempo.Residual[S, Change, O], O any](initial S) Clause {
	return Clause{func(p *Policy) answer {
		state := initial
		inner := p.Changed
		p.Changed = func(x Change) {
			state = state.Step(x)
			if inner != nil {
				inner(x)
			}
		}
		return responder[kont.Ask[O], O](func(cove.View[Candidate, kont.Ask[O]]) O { return state.Observe() })
	}}
}

// RequireOp requires the reply to a single fixed operation of concrete type O.
// The first matching clause is selected at setup and consulted afresh for
// each candidate. No match denies the room. Use [RequireEffects] if the
// operation depends on the candidate or the reply drives another query.
func RequireOp[O kont.Op[O, bool]](op O, clauses ...Clause) Middleware {
	clauses = slices.Clone(clauses)
	return func(next Policy) Policy {
		check := bindOp(&next, op, clauses, false)
		return Require(check)(next)
	}
}

// PreferOp adds the reply to a single fixed operation of concrete type O.
// Like [RequireOp], it binds the first matching clause at setup. The reply
// stays typed even for large prices. No match contributes math.MaxUint64.
func PreferOp[O kont.Op[O, uint64]](op O, clauses ...Clause) Middleware {
	clauses = slices.Clone(clauses)
	return func(next Policy) Policy {
		cost := bindOp(&next, op, clauses, uint64(math.MaxUint64))
		return Prefer(cost)(next)
	}
}

func bindOp[O kont.Op[O, R], R any](next *Policy, op O, clauses []Clause, missing R) func(Candidate) R {
	var first responder[O, R]
	for _, clause := range clauses {
		if clause.install == nil {
			continue
		}
		// Even a shadowed history observes every committed change.
		h := clause.install(next)
		if first == nil {
			first, _ = h.(responder[O, R])
		}
	}
	if first == nil {
		return func(Candidate) R { return missing }
	}
	return func(c Candidate) R { return first(cove.Observe(c, op)) }
}

// The owner reuses one cursor per installation. Consume a clause before
// returning to kont so the resumed computation sees only its successors.
type candidateHandler struct {
	candidate Candidate
	handlers  []answer
	next      int
	missing   kont.Resumed
}

func (h *candidateHandler) Dispatch(op kont.Operation) (kont.Resumed, bool) {
	for h.next < len(h.handlers) {
		handle := h.handlers[h.next]
		h.next++
		if value, ok := handle.respond(h.candidate, op); ok {
			return value, true
		}
	}
	return h.missing, false // Discard the pending continuation.
}

// RequireEffects evaluates a bounded, read-only expression per candidate.
// Build reusable instructions at setup. Supply a non-nil check. If it
// uses kont.Reify, it must produce a fresh capture on each call.
//
// Each clause sees one pending operation. A mismatch forwards it. A match
// resumes once under only the remaining clauses. An unhandled operation
// discards the continuation and denies the room. The computation must own
// no resources or session obligations that would survive discard.
func RequireEffects(check func(Candidate) kont.Expr[bool], clauses ...Clause) Middleware {
	clauses = slices.Clone(clauses)
	return func(next Policy) Policy {
		require := bindEffects(&next, check, clauses, false)
		return Require(require)(next)
	}
}

// PreferEffects adds a price computed under the same shallow clauses and
// obligations as [RequireEffects]. An unanswered operation contributes
// math.MaxUint64. The room remains eligible, even when every price is
// unknown. As with [Prefer], an earlier cost can skip this computation.
func PreferEffects(cost func(Candidate) kont.Expr[uint64], clauses ...Clause) Middleware {
	clauses = slices.Clone(clauses)
	return func(next Policy) Policy {
		price := bindEffects(&next, cost, clauses, uint64(math.MaxUint64))
		return Prefer(price)(next)
	}
}

func bindEffects[R any](next *Policy, query func(Candidate) kont.Expr[R], clauses []Clause, missing R) func(Candidate) R {
	h := candidateHandler{handlers: make([]answer, 0, len(clauses)), missing: missing}
	for _, clause := range clauses {
		if clause.install != nil {
			h.handlers = append(h.handlers, clause.install(next))
		}
	}
	return func(c Candidate) R {
		h.candidate, h.next = c, 0
		return kont.HandleExpr(query(c), &h)
	}
}
