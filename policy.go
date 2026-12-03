// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"time"
	"unsafe"

	"code.hybscloud.com/cove"
)

// Policy failures preserve the caller's resources at rejected admission or
// reservation boundaries. Deadline and guard failures stop admitted endpoints.
var (
	ErrAdmission   = errors.New("urex: admission rejected")
	ErrPolicyGuard = errors.New("urex: policy guard rejected")
	ErrDeadline    = errors.New("urex: policy deadline expired")
)

// Endpoint identifies one admission, independently of descriptor reuse. The
// zero value is invalid. It grants no authority to use a descriptor after close.
type Endpoint struct {
	owner      *policyState
	slot       int
	generation uint64
}

// Admission describes a proposed connection. Outbound is true for Connect;
// its Conn is -1 until socket acquisition. Filters run before state acquisition.
type Admission struct {
	Conn     Conn
	Listener Listener
	Outbound bool
}

// Frontier selects an ordered policy check. Resume is checked explicitly by
// the owner through Policy.Check immediately before a custom resumption.
type Frontier uint8

const (
	AdmissionFrontier Frontier = 1 << iota
	DeliveryFrontier
	SendFrontier
	ResumeFrontier
)

// PolicyView is a synchronous observation. Local is borrowed until the call
// returns; predicates must neither retain nor mutate it or call Runtime methods.
// Now is an explicit process-local clock observation.
type PolicyView[S any] struct {
	Endpoint  Endpoint
	Admission Admission
	Local     *S
	Now       time.Time
}

// PolicyRule checks selected frontiers in declaration order. The first failed
// predicate rejects admission or stops the whole connection at other frontiers.
type PolicyRule[S any] struct {
	At    Frontier
	Check cove.Req[PolicyView[S]]
}

// PolicyOptions provisions a single owner binding. All counts and resources
// are finite. A zero directional limit means no admissions in that direction.
// Callbacks must terminate without panicking or blocking, and must not call
// Runtime/Policy methods. Their allocation costs belong to the caller.
type PolicyOptions[S any] struct {
	Residents           int
	Inbound             int
	Outbound            int
	Reservations        int
	ControlReservations int
	Budget              Resources
	ControlReserve      Resources
	Filter              func(Admission) bool
	// Initialize runs once on zeroed state. Finalize also runs after a failed
	// Initialize and must unwind any partially initialized state.
	Initialize func(*S, Admission) error
	Finalize   func(*S)
	Rules      []PolicyRule[S]
	// IdleTimeout refreshes only on positive raw receive/send completion
	// progress. Use Progress for separately authenticated/message progress.
	IdleTimeout time.Duration
	// ExplicitProgress disables automatic raw-I/O idle refresh. In that mode
	// only successful Progress observations refresh the idle deadline.
	ExplicitProgress bool
	Lifetime         time.Duration
	// MaxExpired bounds scheduled heap expiry targets per Poll; zero uses 64.
	// Frontier checks can independently stop their expired endpoint.
	MaxExpired int
	// IdleCeiling bounds Run's requested park; zero uses one millisecond.
	IdleCeiling time.Duration
	// Observations selects a bounded scalar observation ring; zero disables it.
	// ObservationClock samples process-local elapsed time for retained records.
	Observations     int
	ObservationClock bool
}

// RuntimePolicy is the sealed binding accepted by RuntimeOptions.Policy.
// Construct a typed implementation with NewPolicy. One binding belongs to one
// Runtime for its entire lifetime, including after shutdown.
type RuntimePolicy interface {
	policyState() *policyState
	admit(Admission) (Endpoint, error)
	check(Endpoint, Frontier, time.Time) error
	progress(Endpoint, time.Time)
}

// Policy owns preallocated typed local state, admission limits, resource
// reservations and deadlines. All methods run on the Runtime owner goroutine.
// Do not copy a Policy. Construction allocates; its own policy transitions do
// not allocate. Existing Runtime I/O and user callbacks have separate costs.
// Failure notifications through HandleError follow Runtime dispatch rules;
// callback-requested shutdown preserves the policy operation's original error.
type Policy[S any] struct {
	state   policyState
	options PolicyOptions[S]
	locals  []S
}

// NewPolicy provisions all policy storage and validates configuration once.
// Rules are copied so later edits of the supplied slice cannot change binding.
func NewPolicy[S any](options PolicyOptions[S]) (*Policy[S], error) {
	if options.Residents <= 0 || options.Residents > int(^uint(0)>>1)/2 ||
		options.Inbound < 0 || options.Outbound < 0 ||
		options.Inbound > options.Residents || options.Outbound > options.Residents ||
		options.Reservations < 0 || options.ControlReservations < 0 ||
		options.ControlReservations > options.Reservations ||
		!options.Budget.valid() || !options.ControlReserve.fits(options.Budget) ||
		options.IdleTimeout < 0 || options.Lifetime < 0 || options.MaxExpired < 0 || options.IdleCeiling < 0 || options.Observations < 0 {
		return nil, ErrInvalidParam
	}
	var local S
	if !policyAllocationFits(options.Residents, unsafe.Sizeof(local)) ||
		!policyAllocationFits(options.Residents, unsafe.Sizeof(policySlot{})) ||
		!policyAllocationFits(options.Residents*2, unsafe.Sizeof(policyDeadline{})) ||
		!policyAllocationFits(options.Residents*2, unsafe.Sizeof(int(0))) ||
		!policyAllocationFits(options.Reservations, unsafe.Sizeof(policyClaim{})) ||
		!policyAllocationFits(options.Observations, unsafe.Sizeof(Observation{})) {
		return nil, ErrInvalidParam
	}
	for _, rule := range options.Rules {
		if rule.Check == nil || rule.At == 0 || rule.At & ^(AdmissionFrontier|DeliveryFrontier|SendFrontier|ResumeFrontier) != 0 {
			return nil, ErrInvalidParam
		}
	}
	if options.MaxExpired == 0 {
		options.MaxExpired = 64
	}
	if options.IdleCeiling == 0 {
		options.IdleCeiling = time.Millisecond
	}
	options.Rules = append([]PolicyRule[S](nil), options.Rules...)
	p := &Policy[S]{options: options, locals: make([]S, options.Residents)}
	p.state.init(options.Residents, options.Reservations, options.ControlReservations,
		options.Budget, options.ControlReserve, options.MaxExpired, options.IdleCeiling)
	p.state.finalize = p.finalize
	if options.Observations > 0 {
		p.state.observations = make([]Observation, options.Observations)
		if options.ObservationClock {
			p.state.observationOrigin = time.Now()
		}
	}
	return p, nil
}

func (p *Policy[S]) policyState() *policyState {
	if p == nil {
		return nil
	}
	return &p.state
}

func (p *Policy[S]) admit(a Admission) (Endpoint, error) {
	if p.options.Filter != nil && !p.options.Filter(a) {
		p.state.reject(Endpoint{})
		return Endpoint{}, ErrAdmission
	}
	count, limit := p.state.inbound, p.options.Inbound
	if a.Outbound {
		count, limit = p.state.outbound, p.options.Outbound
	}
	if count >= limit || p.state.free < 0 {
		p.state.reject(Endpoint{})
		return Endpoint{}, ErrWouldBlock
	}
	i := p.state.free
	s := &p.state.slots[i]
	p.state.free = s.next
	s.generation++
	// Exhausted generations permanently retire the slot instead of aliasing.
	if s.generation == 0 {
		p.state.reject(Endpoint{})
		return Endpoint{}, ErrWouldBlock
	}
	s.life = policyVacant.Step(policyReserve)
	s.admission = a
	s.next = -1
	if a.Outbound {
		p.state.outbound++
	} else {
		p.state.inbound++
	}
	p.state.residents++
	e := Endpoint{owner: &p.state, slot: i, generation: s.generation}
	if p.options.Initialize != nil {
		if err := p.options.Initialize(&p.locals[i], a); err != nil {
			p.state.rollback(e)
			return Endpoint{}, err
		}
	}
	now := time.Now()
	if err := p.check(e, AdmissionFrontier, now); err != nil {
		p.state.rollback(e)
		return Endpoint{}, err
	}
	s.life = s.life.Step(policyPublish)
	p.state.increment(&p.state.counts.Admitted)
	p.state.observe(e, AdmittedObservation, 1)
	if p.options.Lifetime > 0 {
		p.state.arm(e, 0, now.Add(p.options.Lifetime))
	}
	if p.options.IdleTimeout > 0 {
		p.state.arm(e, 1, now.Add(p.options.IdleTimeout))
	}
	return e, nil
}

func (p *Policy[S]) finalize(i int) {
	if p.options.Finalize != nil {
		p.options.Finalize(&p.locals[i])
	}
	var zero S
	p.locals[i] = zero
}

// Local returns a borrowed live local state. Stop revokes new lookup, while a
// pointer already borrowed by an active synchronous callback stays valid until
// that callback returns. Outside a callback, end the borrow before any owner
// operation that can stop work. Do not retain pointers across owner turns.
func (p *Policy[S]) Local(e Endpoint) (*S, bool) {
	s := p.state.lookup(e)
	if s == nil || !s.life.Observe().Live {
		return nil, false
	}
	return &p.locals[e.slot], true
}

func (p *Policy[S]) check(e Endpoint, at Frontier, now time.Time) error {
	s := p.state.lookup(e)
	if s == nil || s.life.stopped() {
		return ErrClosed
	}
	if p.state.expired(e, now) {
		return ErrDeadline
	}
	v := PolicyView[S]{Endpoint: e, Admission: s.admission, Local: &p.locals[e.slot], Now: now}
	for _, rule := range p.options.Rules {
		if rule.At&at != 0 && !rule.Check(v) {
			return ErrPolicyGuard
		}
	}
	return nil
}

// Check checks a named frontier using a fresh clock observation. Failure after
// admission closes the connection; callers must not resume after failure.
func (p *Policy[S]) Check(e Endpoint, at Frontier) error {
	err := p.check(e, at, time.Now())
	if err != nil && p.state.runtime != nil {
		p.state.abort(e, err)
	}
	return err
}

// Deadline replaces the endpoint's fixed deadline. A zero deadline disarms it.
// Use process-local time.Now().Add values; serialized wall times do not retain
// a monotonic clock reading. Replacement consumes no additional timer storage.
func (p *Policy[S]) Deadline(e Endpoint, due time.Time) error {
	if s := p.state.lookup(e); s == nil || !s.life.Observe().Live {
		return ErrClosed
	}
	if p.state.expired(e, time.Now()) {
		p.state.abort(e, ErrDeadline)
		return ErrDeadline
	}
	p.state.arm(e, 0, due)
	return nil
}

// NextDeadline returns the earliest armed policy deadline, or zero when none
// is armed. External Poll drivers use it with their finite idle ceiling and
// other readiness obligations. Call it on the Runtime owner goroutine.
func (p *Policy[S]) NextDeadline() time.Time { return p.state.nextDeadline() }

// Progress refreshes the selected idle deadline after qualifying message or
// authenticated progress. Calling it asserts that progress actually occurred;
// would-block, admission and no-op events are not qualifying progress.
func (p *Policy[S]) Progress(e Endpoint) error {
	if s := p.state.lookup(e); s == nil || !s.life.Observe().Live {
		return ErrClosed
	}
	now := time.Now()
	if p.state.expired(e, now) {
		p.state.abort(e, ErrDeadline)
		return ErrDeadline
	}
	if p.options.IdleTimeout > 0 {
		p.state.arm(e, 1, now.Add(p.options.IdleTimeout))
	}
	return nil
}

func (p *Policy[S]) progress(e Endpoint, now time.Time) {
	if p.options.ExplicitProgress || p.options.IdleTimeout == 0 {
		return
	}
	if s := p.state.lookup(e); s != nil && s.life.live() {
		p.state.arm(e, 1, now.Add(p.options.IdleTimeout))
	}
}

// Reserve charges ordinary capacity and returns a ticket on success. Return
// the ticket once after the corresponding use ends. A failed call issues no
// ticket and makes no charge for the requested amount. Deadline expiry stops
// the endpoint and can run callbacks that return earlier reservations before
// Reserve returns. Amounts must be nonnegative. A caller refused for lack of
// capacity can retry after resources are returned. Even a zero-resource request
// needs a ticket. If a free slot exhausts its generation, Reserve reports
// ErrWouldBlock and a retry can use the next free slot.
func (p *Policy[S]) Reserve(e Endpoint, amount Resources) (Reservation, error) {
	return p.state.reserve(e, amount, false)
}

func policyAllocationFits(n int, size uintptr) bool {
	return size == 0 || uintptr(n) <= uintptr(^uint(0)>>1)/size
}

// ReserveControl uses separately provisioned termination capacity, including
// after logical stop. It is only for cancellation, return and end work.
func (p *Policy[S]) ReserveControl(e Endpoint, amount Resources) (Reservation, error) {
	return p.state.reserve(e, amount, true)
}

// Stats returns owner-maintained counters and current occupancy. Handler event
// suppression cannot suppress accounting. Counters saturate and set Overflow.
func (p *Policy[S]) Stats() PolicyStats {
	s := p.state.counts
	s.Residents, s.Inbound, s.Outbound = p.state.residents, p.state.inbound, p.state.outbound
	s.Used = p.state.used.add(p.state.controlUsed)
	return s
}

// PolicyStats separates current physical residency from logical admission.
type PolicyStats struct {
	Admitted, Rejected, Stopped, Retired, Expired uint64
	Overflow                                      bool
	Residents, Inbound, Outbound                  int
	Used                                          Resources
	// These additional counters are enabled with the observation ring. Target
	// and cancellation counts cover native connection CQEs; ReleasedBlocks
	// counts returned provider backing. Pressure counts failed capacity attempts.
	TargetsSettled, CancelsSettled, ReleasedBlocks, Pressure, Dropped uint64
}

// Endpoint returns the live policy identity for conn, when a policy is bound.
func (r *Runtime) Endpoint(conn Conn) (Endpoint, bool) {
	s := r.sends[conn]
	if s == nil || s.endpoint.owner == nil {
		return Endpoint{}, false
	}
	e := s.endpoint
	entry := e.owner.lookup(e)
	return e, entry != nil && entry.life.Observe().Live
}

func (r *Runtime) policyEligibility(conn Conn) error {
	if r.opts.Policy == nil {
		return nil
	}
	e, ok := r.Endpoint(conn)
	if !ok {
		return ErrClosed
	}
	if e.owner.expired(e, time.Now()) {
		return ErrDeadline
	}
	return nil
}

// A deadline observed while submitting for a published endpoint belongs to
// its policy. Stop that admission before its error handler can reenter.
func (r *Runtime) stopExpiredEndpoint(conn Conn, err error) bool {
	if err != ErrDeadline {
		return false
	}
	e, live := r.Endpoint(conn)
	return live && e.owner.abort(e, err)
}
