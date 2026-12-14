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
	"slices"
	"unsafe"

	"code.hybscloud.com/urex/lobby/internal/vacancy"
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
	seat       assignment
	last       record
}

// The live seat always belongs to the session addressing this claim.
type assignment struct {
	room       Room
	generation uint64
	number     uint32
}

func (a assignment) membership(s Session) Membership {
	if a.generation == 0 {
		return Membership{}
	}
	return Membership{Session: s, Room: a.room, Seat: a.number, Generation: a.generation}
}

type record struct {
	sequence uint64
	op       Operation
	result   Result
	arg      argument
}

// A refused Leave can name any session. Preserve its entire seat identity
// even when the caller is unseated. Join and Fill use only the room or pool.
type argument struct {
	room              Room
	sessionGeneration uint64
	seatGeneration    uint64
	sessionSlot, seat uint32
}

// Pool reserves Rooms slots, each with Seats places. Pool IDs are zero-based.
type Pool struct{ Rooms, Seats int }

// Eligible grants an unseated player any available seat in a room.
// For creation, room names the prospective incarnation. The predicate
// runs on the owner and must be pure, bounded and non-reentrant.
type Eligible func(player Player, room Room, creating bool) bool

// Lobby remembers the last sequence, operation, argument and result code
// for each live session. Use the pointer returned by New or NewWithPolicy.
// A copy would share the claims but have its own root for the player index.
type Lobby struct {
	claims  []claim
	players uint32 // Root of the live player index, slot plus one.
	pools   []pool
	policy  Policy
}

// ErrConfig indicates invalid or unrepresentable capacities.
var ErrConfig = errors.New("lobby: invalid capacities")

// New provisions all slots. A nil predicate allows every player. Fill stops
// at the first grant in descending occupancy order, breaking ties by slot.
func New(sessions int, pools []Pool, eligible Eligible) (*Lobby, error) {
	if eligible == nil {
		return NewWithPolicy(sessions, pools)
	}
	return NewWithPolicy(sessions, pools, Require(func(c Candidate) bool {
		return eligible(c.Player, c.Room, c.Occupied == 0)
	}))
}

// NewWithPolicy provisions all slots before installing each middleware once,
// first outermost. Constructors may reuse the input slices without changing
// the configured pools or middleware order. Middleware functions must be
// non-nil. Without middleware it behaves like New with a nil predicate.
// The caller must provide enough memory for the configured capacities.
func NewWithPolicy(sessions int, pools []Pool, middleware ...Middleware) (*Lobby, error) {
	if sessions < 1 || sessions > math.MaxUint32 || len(pools) == 0 || len(pools) > math.MaxUint32 {
		return nil, ErrConfig
	}
	// Count backing bytes before allocating. Each dimension fits in 32 bits,
	// but the product can overflow even a 64-bit address space.
	left := math.MaxInt - sessions*int(unsafe.Sizeof(claim{})) - len(pools)*int(unsafe.Sizeof(pool{}))
	var nrooms, nwords int
	for _, p := range pools {
		if p.Rooms < 1 || p.Seats < 1 || p.Rooms > math.MaxUint32 || p.Seats > math.MaxUint32 {
			return nil, ErrConfig
		}
		words := vacancy.Words(p.Seats) + p.Seats
		perRoom := int(unsafe.Sizeof(room{})) + words*int(unsafe.Sizeof(uint64(0)))
		if p.Rooms > left/perRoom {
			return nil, ErrConfig
		}
		left -= p.Rooms * perRoom
		nrooms += p.Rooms
		nwords += p.Rooms * words
	}
	l := &Lobby{claims: make([]claim, sessions), pools: make([]pool, len(pools))}
	rooms, seats := make([]room, nrooms), make([]uint64, nwords)
	for i, config := range pools {
		p := &l.pools[i]
		words := vacancy.Words(config.Seats)
		n, m := config.Rooms, config.Rooms*(words+config.Seats)
		p.rooms, rooms = rooms[:n:n], rooms[n:]
		p.seats, seats = seats[:m:m], seats[m:]
		p.capacity, p.layout = uint32(config.Seats), vacancy.New(words)
		p.first, p.root = 1, p.initial(0, n)
	}
	if len(middleware) > 0 {
		last := len(middleware) - 1
		outer := make([]Middleware, last)
		copy(outer, middleware)
		l.policy = middleware[last](Policy{})
		for _, layer := range slices.Backward(outer) {
			l.policy = layer(l.policy)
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
	if c.seat.generation != 0 {
		delta = Change{Player: c.player, Before: c.seat.membership(s)}
		l.release(c)
	}
	l.removePlayer(c)
	*c = claim{generation: s.Generation}
	if delta.Player != 0 && l.policy.Changed != nil {
		l.policy.Changed(delta)
	}
	return delta
}

// Valid reports whether the operation has exactly its required arguments.
func (r Request) Valid() bool {
	_, ok := r.argument()
	return ok
}

// Reject unused fields before two requests can compare equal on replay.
func (r *Request) argument() (a argument, ok bool) {
	if r.Sequence == 0 {
		return a, false
	}
	switch r.Op {
	case Join:
		a.room = r.Target
		ok = a.room.Generation != 0 && r.Pool == 0 && r.Seat == (Membership{})
	case Fill:
		a.room.Pool = r.Pool
		ok = r.Target == (Room{}) && r.Seat == (Membership{})
	case Leave:
		a.room = r.Seat.Room
		a.sessionSlot, a.sessionGeneration = r.Seat.Session.Slot, r.Seat.Session.Generation
		a.seat, a.seatGeneration = r.Seat.Seat, r.Seat.Generation
		ok = a.seatGeneration != 0 && a.room.Generation != 0 && a.sessionGeneration != 0 &&
			r.Pool == 0 && r.Target == (Room{})
	case Status:
		ok = r.Pool == 0 && r.Target == (Room{}) && r.Seat == (Membership{})
	}
	return a, ok
}

// Decide applies one authorized request. Exact repetition returns the last
// answer without changing the roster, even when the original answer was a refusal.
func (l *Lobby) Decide(s Session, r Request) (d Decision, change Change) {
	d.Session, d.Sequence = s, r.Sequence
	c := l.current(s)
	if c == nil {
		d.Result = StaleSession
		return d, change
	}
	arg, ok := r.argument()
	if !ok {
		d.Result = Invalid
		return d, change
	}
	old := c.seat
	switch r.Sequence {
	case c.last.sequence:
		if r.Op != c.last.op || arg != c.last.arg {
			d.Result = Mismatch
			return d, change
		}
	case c.last.sequence + 1:
		c.last = record{sequence: r.Sequence, op: r.Op, result: l.apply(s, &r), arg: arg}
	default:
		d.Result = OutOfOrder
		return d, change
	}

	// Only this session's next decision or retirement can change its seat.
	// Both also replace the ledger. A refusal never discloses the current seat.
	d.Result, d.Decided = c.last.result, true
	if d.Result == OK {
		d.Membership = c.seat.membership(s)
		if old != c.seat {
			change = Change{Player: c.player, Before: old.membership(s), After: d.Membership}
			if l.policy.Changed != nil {
				l.policy.Changed(change)
			}
		}
	}
	return d, change
}
