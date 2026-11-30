// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"runtime"
	"testing"
)

func TestObservationPressureCannotBlockRetirement(t *testing.T) {
	f, p, e := nativeState(t)
	p.state.observations = make([]Observation, 2)
	for range 100 {
		p.state.observe(e, PressureObservation, 1)
	}
	p.state.stop(e)
	f.settled(&f.conns[e.slot])
	p.state.settle(e)
	s := p.Stats()
	if s.Residents != 0 || s.Used != (Resources{}) || s.Retired != 1 || s.Pressure != 100 || s.ReleasedBlocks != 1 || s.Dropped != 101 {
		t.Fatalf("overflow changed cleanup: %+v", s)
	}
	var out [2]Observation
	if p.DrainObservations(out[:1]) != 1 || out[0].Kind != PressureObservation || out[0].Generation != e.generation {
		t.Fatal("first drain")
	}
	p.state.observe(e, RetiredObservation, 1)
	if p.DrainObservations(out[:]) != 2 || out[0].Kind != PressureObservation || out[1].Kind != RetiredObservation {
		t.Fatal("wrapped drain")
	}
	if p.DrainObservations(out[:]) != 0 {
		t.Fatal("empty drain")
	}
}

func TestObservationSaturationAndFirstUse(t *testing.T) {
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, Observations: 4, ObservationClock: true})
	if err != nil {
		t.Fatal(err)
	}
	var out [4]Observation
	cycle := func() {
		e, err := p.admit(Admission{})
		if err != nil {
			t.Fatal(err)
		}
		p.state.stop(e)
		p.state.settle(e)
		if p.DrainObservations(out[:]) != 3 {
			t.Fatal("missing frontier")
		}
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	cycle()
	runtime.ReadMemStats(&after)
	if after.Mallocs != before.Mallocs {
		t.Fatal("first observation allocated")
	}
	if out[0].Kind != AdmittedObservation || out[1].Kind != StoppedObservation || out[2].Kind != RetiredObservation || out[0].Elapsed <= 0 {
		t.Fatal("frontier order or clock")
	}
	if n := testing.AllocsPerRun(100, cycle); n != 0 {
		t.Fatalf("reuse allocations %v", n)
	}
	p.state.counts.ReleasedBlocks = ^uint64(0) - 1
	p.state.observe(Endpoint{}, ReleaseObservation, 2)
	if p.Stats().ReleasedBlocks != ^uint64(0) || !p.Stats().Overflow {
		t.Fatal("counter wrapped")
	}
	for range 4 {
		p.state.observe(Endpoint{}, RejectedObservation, 1)
	}
	p.state.counts.Dropped = ^uint64(0)
	if n := testing.AllocsPerRun(100, func() { p.state.observe(Endpoint{}, PressureObservation, 1) }); n != 0 {
		t.Fatal("overflow allocated")
	}
	if p.Stats().Dropped != ^uint64(0) {
		t.Fatal("drop count wrapped")
	}
	if p.DrainObservations(out[:]) != 4 || out[0].Slot != -1 {
		t.Fatal("identity-less observation")
	}
}

func TestObservationDisabled(t *testing.T) {
	f, p, e := nativeState(t)
	p.state.observe(e, PressureObservation, 1)
	p.state.stop(e)
	f.settled(&f.conns[e.slot])
	p.state.settle(e)
	if s := p.Stats(); s.Pressure != 0 || s.ReleasedBlocks != 0 || s.Dropped != 0 || s.Retired != 1 {
		t.Fatal(s)
	}
	var dst [1]Observation
	if p.DrainObservations(dst[:]) != 0 {
		t.Fatal("disabled ring")
	}
}
