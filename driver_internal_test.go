// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"testing"
	"time"
)

func TestDriverDeadlineAndSnapshotObligations(t *testing.T) {
	d, _ := NewDriver(DriverOptions{Step: func(time.Time, bool) DriverState { return DriverState{} }})
	r := &Runtime{ctx: context.Background(), drivers: []*Driver{d}, routes: newBoundedTokenRouteTable[runtimeCompletionRoute](1)}
	d.deadline = time.Now().Add(time.Millisecond)
	if got := r.idleDeadline(); got != d.deadline {
		t.Fatalf("deadline: %v", got)
	}
	if w := r.snapshotWorld(); w.ServiceObligations != 1 {
		t.Fatalf("world obligations: %d", w.ServiceObligations)
	}
	d.retired = true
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
