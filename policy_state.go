// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"time"

	"code.hybscloud.com/tempo"
)

// policyLife describes the history of one admission. The slot owns its resources.
type policyLife uint8

var _ tempo.Residual[policyLife, policyEvent, policyObservation] = policyLife(0)

const (
	policyVacant policyLife = iota
	policyReserved
	policyLive
	policyStopped
	policySettled
)

func (r policyLife) reserved() bool { return r != policyVacant }
func (r policyLife) live() bool     { return r == policyLive }
func (r policyLife) stopped() bool  { return r == policyStopped || r == policySettled }
func (r policyLife) settled() bool  { return r == policySettled }

type policyObservation struct{ Live, Stopped, Settled bool }
type policyEvent uint8

const (
	policyReserve policyEvent = iota
	policyPublish
	policyStop
	policySettle
)

func (r policyLife) Observe() policyObservation {
	return policyObservation{r.live(), r.stopped(), r.settled()}
}
func (r policyLife) Step(e policyEvent) policyLife {
	switch e {
	case policyReserve:
		if r == policyVacant {
			return policyReserved
		}
	case policyPublish:
		if r == policyReserved {
			return policyLive
		}
	case policyStop:
		if r == policyReserved || r == policyLive {
			return policyStopped
		}
	case policySettle:
		if r == policyStopped {
			return policySettled
		}
	}
	return r
}

type policySlot struct {
	generation uint64
	life       policyLife
	admission  Admission
	claims     int
	next       int
	queued     bool
}

type policyState struct {
	runtime                                   *Runtime
	slots                                     []policySlot
	free                                      int
	residents, inbound, outbound              int
	finalize                                  func(int)
	retiredHead, retiredTail                  int
	depth                                     int
	claims                                    []policyClaim
	ordinaryFree, controlFree                 int
	budget, controlReserve, used, controlUsed Resources
	deadlines                                 []policyDeadline
	deadlineKinds                             int
	heap                                      []int
	maxExpired                                int
	idleCeiling                               time.Duration
	counts                                    PolicyStats
	observations                              []Observation
	observationHead, observationLength        int
	observationOrigin                         time.Time
}

func (p *policyState) init(n, claims, control int, budget, reserve Resources, maxExpired int, idle time.Duration) {
	p.slots = make([]policySlot, n)
	for i := range p.slots {
		p.slots[i].next = i + 1
	}
	p.slots[n-1].next = -1
	p.retiredHead, p.retiredTail = -1, -1
	p.claims = make([]policyClaim, claims)
	p.ordinaryFree, p.controlFree = -1, -1
	for i := range p.claims {
		free := &p.ordinaryFree
		if i < control {
			free = &p.controlFree
			p.claims[i].control = true
		}
		p.claims[i].next, *free = *free, i
	}
	p.budget, p.controlReserve = budget, reserve
	p.deadlineKinds = 2
	p.deadlines = make([]policyDeadline, 2*n)
	for i := range p.deadlines {
		p.deadlines[i].index = -1
	}
	p.heap = make([]int, 0, 2*n)
	p.maxExpired, p.idleCeiling = maxExpired, idle
}

func (p *policyState) lookup(e Endpoint) *policySlot {
	if e.owner != p || e.generation == 0 {
		return nil
	}
	s := &p.slots[e.slot]
	if s.generation != e.generation || !s.life.reserved() {
		return nil
	}
	return s
}

func (p *policyState) live(e Endpoint) bool {
	s := p.lookup(e)
	return s != nil && s.life.Observe().Live
}

func (p *policyState) reject(e Endpoint) {
	p.increment(&p.counts.Rejected)
	p.observe(e, RejectedObservation, 1)
}

func (p *policyState) rollback(e Endpoint) {
	p.reject(e)
	p.stop(e)
	p.settle(e)
}

func (p *policyState) stop(e Endpoint) {
	s := p.lookup(e)
	if s == nil || s.life.stopped() {
		return
	}
	s.life = s.life.Step(policyStop)
	if s.admission.Outbound {
		p.outbound--
	} else {
		p.inbound--
	}
	for kind := range p.deadlineKinds {
		p.disarm(e.slot*p.deadlineKinds + kind)
	}
	p.increment(&p.counts.Stopped)
	p.observe(e, StoppedObservation, 1)
}

func (p *policyState) settle(e Endpoint) {
	s := p.lookup(e)
	if s == nil {
		return
	}
	s.life = s.life.Step(policySettle)
	p.tryRetire(e.slot)
}

func (p *policyState) tryRetire(i int) {
	s := &p.slots[i]
	if !s.life.settled() || s.claims != 0 || s.queued {
		return
	}
	if p.depth != 0 || p.runtime != nil && (p.runtime.dispatchActive || p.runtime.shutdownActive) {
		s.queued = true
		s.next = -1
		if p.retiredTail < 0 {
			p.retiredHead = i
		} else {
			p.slots[p.retiredTail].next = i
		}
		p.retiredTail = i
		return
	}
	p.release(i)
}

func (p *policyState) release(i int) {
	s := &p.slots[i]
	e := Endpoint{p, i, s.generation}
	p.finalize(i)
	s.life = policyVacant
	s.admission = Admission{}
	s.queued = false
	s.next, p.free = p.free, i
	p.residents--
	p.increment(&p.counts.Retired)
	p.observe(e, RetiredObservation, 1)
}

func (p *policyState) finish() {
	if p.depth != 0 {
		return
	}
	for p.retiredHead >= 0 {
		i := p.retiredHead
		p.retiredHead = p.slots[i].next
		p.slots[i].queued = false
		// A control reservation may have been added while callback retirement
		// was deferred. Its later return will retry retirement.
		if p.slots[i].claims == 0 {
			p.release(i)
		}
	}
	p.retiredTail = -1
}

func (p *policyState) abort(e Endpoint, reason error) bool {
	return p.fail(e, reason, nil)
}

// A failed send target has released its head. Stop admission and publish the
// input cause before that receipt can run application code on the owner.
// The result records whether this call delivered reason to HandleError.
func (p *policyState) fail(e Endpoint, reason error, failedSend *framedConn) bool {
	s := p.lookup(e)
	if s == nil || s.life.stopped() {
		return false
	}
	r := p.runtime
	conn := s.admission.Conn
	ownsDispatch := !r.dispatchActive && !r.shutdownActive
	if ownsDispatch {
		r.dispatchActive = true
	}
	p.depth++
	if r.opts.Framed != nil {
		r.opts.Framed.conns[e.slot].failInput(reason)
	}
	if reason == ErrDeadline {
		p.increment(&p.counts.Expired)
		p.observe(e, ExpiredObservation, 1)
	}
	p.stop(e)
	if failedSend != nil {
		r.opts.Framed.complete(failedSend, reason)
	}
	r.handler.HandleError(r.runtimeContext(), reason)
	if current := r.sends[conn]; current != nil && current.endpoint == e {
		_ = r.Close(conn)
	}
	p.depth--
	if ownsDispatch {
		_ = r.finishDispatch(nil)
	}
	return true
}

func (p *policyState) increment(counter *uint64) {
	if *counter == ^uint64(0) {
		p.counts.Overflow = true
	} else {
		*counter++
	}
}
