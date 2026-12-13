// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package match

import (
	"encoding/binary"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/urex/dispatch"
	"code.hybscloud.com/urex/lobby"
)

const (
	maxPath = 24
	// MaxRequest bounds the unframed payload, including the longest accepted name.
	MaxRequest = 9 + maxPath + 40
	// ReplySize includes session identity, sequence, result, decision flag and membership.
	ReplySize = 62
)

var order = binary.BigEndian

func session(b []byte) lobby.Session {
	return lobby.Session{Slot: order.Uint32(b), Generation: order.Uint64(b[4:])}
}
func room(b []byte) lobby.Room {
	return lobby.Room{Pool: order.Uint32(b), Slot: order.Uint32(b[4:]), Generation: order.Uint64(b[8:])}
}
func seat(b []byte) lobby.Membership {
	return lobby.Membership{Session: session(b), Room: room(b[12:]), Seat: order.Uint32(b[28:]), Generation: order.Uint64(b[32:])}
}
func putSession(b []byte, s lobby.Session) {
	order.PutUint32(b, s.Slot)
	order.PutUint64(b[4:], s.Generation)
}
func putRoom(b []byte, r lobby.Room) {
	order.PutUint32(b, r.Pool)
	order.PutUint32(b[4:], r.Slot)
	order.PutUint64(b[8:], r.Generation)
}
func putSeat(b []byte, m lobby.Membership) {
	putSession(b, m.Session)
	putRoom(b[12:], m.Room)
	order.PutUint32(b[28:], m.Seat)
	order.PutUint64(b[32:], m.Generation)
}

// Encode writes one request to caller storage, returning zero for an invalid request.
func Encode(dst *[MaxRequest]byte, r lobby.Request, path bool) int {
	if !r.Valid() {
		return 0
	}
	order.PutUint64(dst[:], r.Sequence)
	i := 9
	for _, a := range actions {
		if a.op != r.Op {
			continue
		}
		if path {
			dst[8] = byte(len(a.path))
			i += copy(dst[i:], a.path)
		} else {
			dst[8] = 0
			order.PutUint16(dst[i:], a.code)
			i += 2
		}
		break
	}
	switch r.Op {
	case lobby.Fill:
		order.PutUint32(dst[i:], r.Pool)
		i += 4
	case lobby.Join:
		putRoom(dst[i:], r.Target)
		i += 16
	case lobby.Leave:
		putSeat(dst[i:], r.Seat)
		i += 40
	}
	return i
}

// Decode checks one complete message against the match vocabulary before
// entering the guard and middleware. Only a Hit returns the original owned
// command. A shared table can omit or add bindings. Only names in the
// match vocabulary can reach its actions through Decode.
func Decode[C any](t *dispatch.Table[C, Body, lobby.Request], ctx C, data []byte) (lobby.Request, dispatch.Status) {
	var zero lobby.Request
	if len(data) < 9 || len(data) > MaxRequest {
		return zero, dispatch.Invalid
	}
	b := Body{Sequence: order.Uint64(data)}
	n := int(data[8])
	data = data[9:]
	var name dispatch.Name
	if n == 0 {
		if len(data) < 2 {
			return zero, dispatch.Invalid
		}
		name = dispatch.Code(order.Uint16(data))
		data = data[2:]
	} else {
		if n > maxPath || len(data) < n {
			return zero, dispatch.Invalid
		}
		name = dispatch.Path(string(data[:n]))
		data = data[n:]
	}
	// Keep the argument shape until it agrees with the name. A missing
	// pool and pool zero would otherwise produce identical bodies.
	var op lobby.Operation
	switch len(data) {
	case 0:
		op = lobby.Status
	case 4:
		op = lobby.Fill
		b.Pool = order.Uint32(data)
	case 16:
		op = lobby.Join
		b.Target = room(data)
	case 40:
		op = lobby.Leave
		b.Seat = seat(data)
	default:
		return zero, dispatch.Invalid
	}
	q := b.request(op)
	if !q.Valid() {
		return zero, dispatch.Invalid
	}
	want := namedOperation(name)
	if want == 0 {
		// Preserve the table's grammar without invoking an unrelated action.
		if !t.ValidName(name) {
			return zero, dispatch.Invalid
		}
		return zero, dispatch.Miss
	}
	if op != want {
		return zero, dispatch.Invalid
	}
	r, status := t.Apply(name, cove.Observe(ctx, b))
	if status != dispatch.Hit {
		return zero, status
	}
	// The client matches replies against the command it sent.
	if r != q {
		return zero, dispatch.Invalid
	}
	return r, status
}

// Reply encodes a decision or an attempt refusal. Sequence zero identifies
// the initial claim response on a binding that opens one session at a time.
func Reply(d lobby.Decision) (b [ReplySize]byte) {
	putSession(b[:], d.Session)
	order.PutUint64(b[12:], d.Sequence)
	b[20] = byte(d.Result)
	if d.Decided {
		b[21] = 1
	}
	putSeat(b[22:], d.Membership)
	return b
}

// ReadReply checks the reply envelope. Use [Pending.Step] to match the request.
func ReadReply(b []byte) (lobby.Decision, bool) {
	if len(b) != ReplySize || b[21] > 1 {
		return lobby.Decision{}, false
	}
	d := lobby.Decision{Session: session(b), Sequence: order.Uint64(b[12:]), Result: lobby.Result(b[20]), Decided: b[21] == 1, Membership: seat(b[22:])}
	if !validReply(d) {
		return lobby.Decision{}, false
	}
	return d, true
}
