// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestDriverDeadlineAndSnapshotObligations(t *testing.T) {
	now := time.Unix(1, 0)
	due := now.Add(time.Millisecond)
	d, err := NewDriver(DriverOptions{Step: func(now time.Time, _ bool) DriverState {
		return DriverState{Deadline: due, Retired: !now.Before(due)}
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{ctx: context.Background(), drivers: []*Driver{d}, routes: newBoundedTokenRouteTable[runtimeCompletionRoute](1)}
	r.stepDrivers(now)
	if got := r.idleDeadline(); got != due {
		t.Fatalf("deadline: %v", got)
	}
	if w := r.snapshotWorld(); w.ServiceObligations != 1 {
		t.Fatalf("world obligations: %d", w.ServiceObligations)
	}
	if !r.stepDrivers(due) || len(r.drivers) != 0 {
		t.Fatal("last driver did not leave the schedule at its deadline")
	}
	if got := r.idleDeadline(); !got.IsZero() {
		t.Fatalf("retired deadline: %v", got)
	}
	if w := r.snapshotWorld(); w.ServiceObligations != 0 {
		t.Fatalf("retired obligations: %d", w.ServiceObligations)
	}
	if RuntimeWorldValid(RuntimeWorld{Stopped: true, ServiceObligations: 1}) || RuntimeWorldValid(RuntimeWorld{ServiceObligations: -1}) {
		t.Fatal("invalid service world")
	}
}

func TestDriverRetirementOrder(t *testing.T) {
	mux := new(ServeMux)
	var drivers [5]*Driver
	for i := range drivers {
		d, err := NewDriver(DriverOptions{Step: func(time.Time, bool) DriverState {
			return DriverState{Retired: i%2 == 0}
		}})
		if err != nil {
			t.Fatal(err)
		}
		mux.Handle(d.Middleware()(NoopHandler{}))
		drivers[i] = d
	}
	r := new(Runtime)
	bindRuntimeGraph(mux, r)
	if got := FirstUseAllocs(func() { r.stepDrivers(time.Time{}) }); got != 0 {
		t.Fatalf("retirement allocated %v times", got)
	}
	want := []*Driver{drivers[1], drivers[3]}
	if !slices.Equal(r.drivers, want) {
		t.Fatalf("live drivers %v, want %v", r.drivers, want)
	}
	// A new handler exposes the same service through an embedded pointer.
	type alias struct {
		NoopHandler
		*Driver
	}
	mux.Handle(&alias{Driver: drivers[0]})
	if err := drivers[0].Wake(); err != ErrClosed || !slices.Equal(r.drivers, want) {
		t.Fatalf("retired driver wake %v, schedule %v", err, r.drivers)
	}
}

func TestDriverShutdownAtRetirement(t *testing.T) {
	var r *Runtime
	var steps, stops, cleanup []int
	mux := new(ServeMux)
	for i := range 4 {
		d, err := NewDriver(DriverOptions{
			Step: func(_ time.Time, stopping bool) DriverState {
				if stopping {
					cleanup = append(cleanup, i)
					return DriverState{Retired: true}
				}
				steps = append(steps, i)
				if i == 2 {
					// Driver 0 retired, 1 parked and 3 has yet to run.
					if got := r.snapshotWorld().ServiceObligations; got != 3 {
						t.Errorf("live drivers during step: %d", got)
					}
					if err := r.Shutdown(); err != ErrWouldBlock {
						t.Errorf("callback shutdown: %v", err)
					}
				}
				return DriverState{Retired: i != 1}
			},
			Stop: func() { stops = append(stops, i) },
		})
		if err != nil {
			t.Fatal(err)
		}
		mux.Handle(d.Middleware()(NoopHandler{}))
	}
	r = newInternalTestRuntime(t, mux)
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.Poll(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(steps, []int{0, 1, 2}) || !slices.Equal(stops, []int{1, 3}) || !slices.Equal(cleanup, stops) {
		t.Fatalf("steps %v, stops %v, cleanup %v", steps, stops, cleanup)
	}
}

func TestDriverServiceAllocationsAndFairness(t *testing.T) {
	first, second := 0, 0
	a, _ := NewDriver(DriverOptions{Step: func(time.Time, bool) DriverState { first++; return DriverState{Ready: true} }})
	b, _ := NewDriver(DriverOptions{Step: func(time.Time, bool) DriverState { second++; return DriverState{Ready: true} }})
	r := &Runtime{drivers: []*Driver{a, b}}
	if got := testing.AllocsPerRun(100, func() { r.stepDrivers(time.Time{}) }); got != 0 {
		t.Fatalf("allocations: %v", got)
	}
	if first != second || first != 101 {
		t.Fatalf("round fairness: %d %d", first, second)
	}
}
