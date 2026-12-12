// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package lobby serializes claims, open-room placement and request replay.
// One owner drives a Lobby, including administration and retirement.
package lobby

import (
	"errors"
	"math"
	"unsafe"
)

// Player is a nonzero authenticated identity, independent of the return path.
type Player uint64

// Session names a slot in a Lobby. Issue strictly increasing, nonzero generations per slot.
type Session struct {
	Slot       uint32
	Generation uint64
}

// Room names one occupation of a room slot in a configured pool.
type Room struct {
	Pool, Slot uint32
	Generation uint64
}

// Membership names the exact seat issued to a session. The zero value means unseated.
type Membership struct {
	Session    Session
	Room       Room
	Seat       uint32
	Generation uint64
}

// Change describes a real roster change. A replay always yields the zero Change.
type Change struct {
	Player        Player
	Before, After Membership
}

// Operation specifies the semantic argument of a request.
type Operation uint8

const (
	Join   Operation = iota + 1 // Target
	Fill                        // Pool
	Leave                       // Seat
	Status                      // No arguments
)

// Request is an owned command. Unused fields must be zero.
// A live session starts at sequence one and allows one outstanding request.
type Request struct {
	Sequence uint64
	Op       Operation
	Pool     uint32
	Target   Room
	Seat     Membership
}

// Result distinguishes committed answers from requests refused before a decision.
type Result uint8

const (
	Invalid Result = iota
	OK
	Conflict    // A competing claim or a seat in another room.
	Unavailable // The named room or seat is stale, closed or full.
	Ineligible
	PoolFull
	StaleSession
	OutOfOrder
	Mismatch // Same sequence, different command.
)

// Decision identifies the request and any membership returned to its caller.
// Decided includes domain refusals. A client advances only on a matching decision.
type Decision struct {
	Session    Session
	Sequence   uint64
	Result     Result
	Membership Membership
	Decided    bool
}

type claim struct {
	// The array index supplies Session.Slot.
	generation uint64
	children   [2]uint32
	player     Player
	seat       Membership
	last       Request
	result     Result
}

// Only this session's next decision or retirement can change its seat.
// Both also replace the ledger. A refusal never discloses the current seat.
func (c *claim) decision(s Session) Decision {
	d := Decision{Session: s, Sequence: c.last.Sequence, Result: c.result, Decided: true}
	if c.result == OK {
		d.Membership = c.seat
	}
	return d
}

// Pool reserves Rooms slots, each with Seats places. Pool IDs are zero-based.
type Pool struct{ Rooms, Seats int }

// Eligible checks an unseated player's candidate room on the owner. The
// grant covers every available seat in that room. For creation the room
// is prospective. The predicate must be bounded, pure and non-reentrant.
type Eligible func(player Player, room Room, creating bool) bool

// Lobby retains the last request and result code per live session.
// Use the pointer returned by New. A copy would share the claims but
// have its own root for the player index.
type Lobby struct {
	claims   []claim
	players  uint32 // Root of the live player index, slot plus one.
	pools    [][]room
	eligible Eligible
}

// ErrConfig indicates invalid or unrepresentable capacities.
var ErrConfig = errors.New("lobby: invalid capacities")

// New provisions all slots. A nil predicate allows every player.
// The caller must provide enough memory for the configured capacities.
func New(sessions int, pools []Pool, eligible Eligible) (*Lobby, error) {
	if sessions < 1 || sessions > math.MaxUint32 || len(pools) == 0 || len(pools) > math.MaxUint32 {
		return nil, ErrConfig
	}
	// Count backing bytes before allocating. Each dimension fits in 32 bits,
	// but the product can overflow even a 64-bit address space.
	left := math.MaxInt - sessions*int(unsafe.Sizeof(claim{})) - len(pools)*int(unsafe.Sizeof([]room{}))
	var nrooms, nseats int
	for _, p := range pools {
		if p.Rooms < 1 || p.Seats < 1 || p.Rooms > math.MaxUint32 || p.Seats > math.MaxUint32 {
			return nil, ErrConfig
		}
		perRoom := int(unsafe.Sizeof(room{})) + p.Seats*int(unsafe.Sizeof(place{}))
		if p.Rooms > left/perRoom {
			return nil, ErrConfig
		}
		left -= p.Rooms * perRoom
		nrooms += p.Rooms
		nseats += p.Rooms * p.Seats
	}
	l := &Lobby{claims: make([]claim, sessions), pools: make([][]room, len(pools)), eligible: eligible}
	rooms, seats := make([]room, nrooms), make([]place, nseats)
	for i, p := range pools {
		l.pools[i], rooms = rooms[:p.Rooms:p.Rooms], rooms[p.Rooms:]
		for j := range l.pools[i] {
			l.pools[i][j].seats, seats = seats[:p.Seats:p.Seats], seats[p.Seats:]
		}
	}
	return l, nil
}

// Capacity reports how many independent session slots the owner can assign.
func (l *Lobby) Capacity() int { return len(l.claims) }

// Claim associates an authenticated player with a fresh slot incarnation.
// A refused fresh claim on a vacant slot consumes that generation.
func (l *Lobby) Claim(s Session, p Player) Result {
	if p == 0 || s.Generation == 0 || int(s.Slot) >= len(l.claims) {
		return Invalid
	}
	c := &l.claims[s.Slot]
	if c.player != 0 || s.Generation <= c.generation {
		return StaleSession
	}
	c.generation = s.Generation
	link := l.playerLink(p)
	if *link != 0 {
		return Conflict
	}
	c.player = p
	*link = s.Slot + 1
	return OK
}

func (l *Lobby) current(s Session) *claim {
	if int(s.Slot) >= len(l.claims) {
		return nil
	}
	c := &l.claims[s.Slot]
	if c.player == 0 || c.generation != s.Generation {
		return nil
	}
	return c
}

// Retire releases the matching session, even when no reply can be delivered.
func (l *Lobby) Retire(s Session) Change {
	c := l.current(s)
	if c == nil {
		return Change{}
	}
	delta := Change{}
	if c.seat.Generation != 0 {
		delta = Change{Player: c.player, Before: c.seat}
		l.release(c)
	}
	l.removePlayer(c)
	*c = claim{generation: s.Generation}
	return delta
}

// Valid reports whether the operation has exactly its required arguments.
func (r Request) Valid() bool {
	if r.Sequence == 0 {
		return false
	}
	blank := Request{Sequence: r.Sequence, Op: r.Op}
	switch r.Op {
	case Join:
		if r.Target.Generation == 0 {
			return false
		}
		blank.Target = r.Target
	case Fill:
		blank.Pool = r.Pool
	case Leave:
		if r.Seat.Generation == 0 || r.Seat.Room.Generation == 0 || r.Seat.Session.Generation == 0 {
			return false
		}
		blank.Seat = r.Seat
	case Status:
	default:
		return false
	}
	return r == blank
}

// Decide applies one authorized request. Exact repetition returns the last
// answer without changing the roster, even when the original answer was a refusal.
func (l *Lobby) Decide(s Session, r Request) (Decision, Change) {
	d := Decision{Session: s, Sequence: r.Sequence}
	c := l.current(s)
	switch {
	case c == nil:
		d.Result = StaleSession
	case !r.Valid():
		d.Result = Invalid
	case r.Sequence == c.last.Sequence:
		if r == c.last {
			return c.decision(s), Change{}
		}
		d.Result = Mismatch
	case r.Sequence != c.last.Sequence+1:
		d.Result = OutOfOrder
	default:
		old := c.seat
		c.last, c.result = r, l.apply(s, r)
		d = c.decision(s)
		if old != c.seat {
			return d, Change{Player: c.player, Before: old, After: c.seat}
		}
	}
	return d, Change{}
}
