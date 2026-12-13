// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import "code.hybscloud.com/urex/lobby"

// One ordinary credit pins its slot and request through the last offer.
// The origin owns the links. The owner publishes the result and any seat
// fields missing from the request before advancing answered.
type exchange struct {
	prev, next       credit          // Free stack uses next. Ready replies form a ring.
	stalled          int             // Current pass label while awaiting a wake.
	slot             uint32          // Origin-local index. The slot supplies the generation.
	op               lobby.Operation // Zero for a claim.
	result           lobby.Result
	decided          bool
	seated           bool
	playerOrSequence uint64
	body             payload
}

// Each command occupies a prefix. A returned seat uses the first three
// fields and belongs to the session pinned by the exchange. Leave alone
// supplies its own session and never returns a seat.
type payload struct {
	room              lobby.Room
	seatGeneration    uint64
	seat              uint32
	sessionSlot       uint32
	sessionGeneration uint64
}

func (e *exchange) prepare(q *lobby.Request) {
	e.playerOrSequence, e.op = q.Sequence, q.Op
	switch q.Op {
	case lobby.Fill:
		e.body.room.Pool = q.Pool
	case lobby.Join:
		e.body.room = q.Target
	case lobby.Leave:
		e.body.room = q.Seat.Room
		e.body.seat, e.body.seatGeneration = q.Seat.Seat, q.Seat.Generation
		e.body.sessionSlot, e.body.sessionGeneration = q.Seat.Session.Slot, q.Seat.Session.Generation
	}
}

// Publish has validated q, so unused fields are zero. Compare only the
// pending request's fields. The owner may already be writing the rest.
func (e *exchange) matches(q *lobby.Request) bool {
	if e.playerOrSequence != q.Sequence || e.op != q.Op {
		return false
	}
	switch e.op {
	case lobby.Fill:
		return q.Pool == e.body.room.Pool
	case lobby.Join:
		return q.Target == e.body.room
	case lobby.Leave:
		m := &q.Seat
		return m.Room == e.body.room && m.Seat == e.body.seat && m.Generation == e.body.seatGeneration &&
			m.Session.Slot == e.body.sessionSlot && m.Session.Generation == e.body.sessionGeneration
	}
	return e.op == lobby.Status
}

func (e *exchange) request() (q lobby.Request) {
	q.Sequence, q.Op = e.playerOrSequence, e.op
	switch e.op {
	case lobby.Fill:
		q.Pool = e.body.room.Pool
	case lobby.Join:
		q.Target = e.body.room
	case lobby.Leave:
		q.Seat.Room = e.body.room
		q.Seat.Seat, q.Seat.Generation = e.body.seat, e.body.seatGeneration
		q.Seat.Session = lobby.Session{Slot: e.body.sessionSlot, Generation: e.body.sessionGeneration}
	}
	return q
}

// The slot and request already fix the session and sequence. Rewriting
// even an identical pool or room would race with a duplicate.
func (e *exchange) complete(result lobby.Result, decided bool, m lobby.Membership) {
	e.result, e.decided = result, decided
	e.seated = m.Generation != 0
	if !e.seated {
		return
	}
	switch e.op {
	case lobby.Status:
		e.body.room = m.Room
	case lobby.Fill:
		e.body.room.Slot, e.body.room.Generation = m.Room.Slot, m.Room.Generation
	}
	e.body.seat, e.body.seatGeneration = m.Seat, m.Generation
}

// The lobby may already have retired this seat. Read only the exchange
// and its still-reserved session, never the current roster.
func (e *exchange) reply(s lobby.Session) (d lobby.Decision) {
	d.Session, d.Result = s, e.result
	if e.op == 0 {
		return d // The player stays private. Claim answers use sequence zero.
	}
	d.Sequence, d.Decided = e.playerOrSequence, e.decided
	if e.seated {
		d.Membership.Session, d.Membership.Room = s, e.body.room
		d.Membership.Seat, d.Membership.Generation = e.body.seat, e.body.seatGeneration
	}
	return d
}
