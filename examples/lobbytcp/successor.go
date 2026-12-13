// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobbytcp

import "code.hybscloud.com/urex/lobby"

// A successor waits behind a replay of delivery.sent, which fixes its
// sequence. Only Leave supplies a session generation, always nonzero.
// Even a refused Leave must remember the session the client supplied.
type successor struct {
	room              lobby.Room
	sessionGeneration uint64
	seatOrOp          uint64 // Seat generation for Leave, operation otherwise.
	number            uint32 // Seat number for Leave, pool for Fill.
	slot              uint32 // Session slot for Leave, next link while free.
}

// Decode has checked that all unused arguments are zero.
func packSuccessor(q *lobby.Request) successor {
	if q.Op != lobby.Leave {
		return successor{room: q.Target, seatOrOp: uint64(q.Op), number: q.Pool}
	}
	m := &q.Seat
	return successor{
		room: m.Room, sessionGeneration: m.Session.Generation,
		seatOrOp: m.Generation, number: m.Seat, slot: m.Session.Slot,
	}
}

func (s *successor) request(sequence uint64) lobby.Request {
	if s.sessionGeneration == 0 {
		return lobby.Request{
			Sequence: sequence, Op: lobby.Operation(s.seatOrOp),
			Target: s.room, Pool: s.number,
		}
	}
	return lobby.Request{Sequence: sequence, Op: lobby.Leave, Seat: lobby.Membership{
		Session: lobby.Session{Slot: s.slot, Generation: s.sessionGeneration},
		Room:    s.room, Seat: s.number, Generation: s.seatOrOp,
	}}
}

// Only the owner can confirm that the pending retry was an exact replay.
// Until then, keep a single successor of the last transferred decision.
func (h *handler) wait(p *delivery, q *lobby.Request) bool {
	if p.sent == 0 || p.sent != q.Sequence-1 {
		return false
	}
	next := packSuccessor(q)
	if p.held != 0 {
		return h.waiting[p.held-1] == next
	}
	// Every wait owns a distinct exchange. This pending exchange
	// has no wait yet, so at least one cell is free.
	p.held = h.free
	w := &h.waiting[p.held-1]
	h.free, *w = w.slot, next
	h.origin.Wake(p.session) // A parked replay no longer needs write capacity.
	h.wake = true
	return true
}

func (h *handler) releaseWait(id uint32) {
	h.waiting[id-1] = successor{slot: h.free}
	h.free = id
}
