// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "time"

// ObservationKind names an owner frontier, not an application acknowledgment.
type ObservationKind uint8

const (
	AdmittedObservation ObservationKind = iota + 1
	RejectedObservation
	StoppedObservation
	TargetObservation
	CancelObservation
	ReleaseObservation
	RetiredObservation
	ExpiredObservation
	PressureObservation
)

// Observation contains scalar data only. Slot and Generation name an admission;
// Slot is -1 when rejection precedes identity acquisition. Count is one except
// ReleaseObservation, which counts provider blocks made reusable. Elapsed is
// process-local monotonic time since observer construction, when enabled.
// These records neither own resources nor form an exact trace after any drop.
type Observation struct {
	Kind       ObservationKind
	Slot       int
	Generation uint64
	Count      uint64
	Elapsed    time.Duration
}

func (p *policyState) observe(e Endpoint, kind ObservationKind, count uint64) {
	if len(p.observations) == 0 {
		return
	}
	var counter *uint64
	switch kind {
	case TargetObservation:
		counter = &p.counts.TargetsSettled
	case CancelObservation:
		counter = &p.counts.CancelsSettled
	case ReleaseObservation:
		counter = &p.counts.ReleasedBlocks
	case PressureObservation:
		counter = &p.counts.Pressure
	}
	if counter != nil {
		p.addCounter(counter, count)
	}
	if p.observationLength == len(p.observations) {
		p.increment(&p.counts.Dropped)
		return
	}
	x := Observation{Kind: kind, Slot: e.slot, Generation: e.generation, Count: count}
	if e.owner == nil {
		x.Slot = -1
	}
	if !p.observationOrigin.IsZero() {
		x.Elapsed = time.Since(p.observationOrigin)
	}
	p.observations[(p.observationHead+p.observationLength)%len(p.observations)] = x
	p.observationLength++
}

func (p *policyState) addCounter(counter *uint64, amount uint64) {
	if ^uint64(0)-*counter < amount {
		*counter, p.counts.Overflow = ^uint64(0), true
	} else {
		*counter += amount
	}
}

// DrainObservations copies at most len(dst) scalar records in order and frees
// their ring slots. Call it on the owner goroutine; it never invokes an exporter,
// touches payloads, waits, or obtains ordinary capacity. Stats.Dropped records
// omitted observations. A full ring cannot suppress mandatory cleanup.
func (p *Policy[S]) DrainObservations(dst []Observation) int {
	s := &p.state
	n := min(len(dst), s.observationLength)
	if n == 0 {
		return 0
	}
	first := min(n, len(s.observations)-s.observationHead)
	copy(dst[:first], s.observations[s.observationHead:s.observationHead+first])
	copy(dst[first:n], s.observations[:n-first])
	s.observationHead = (s.observationHead + n) % len(s.observations)
	s.observationLength -= n
	return n
}
