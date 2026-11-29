// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package main

import (
	"testing"

	"code.hybscloud.com/tempo"
	"code.hybscloud.com/zcall"
)

func TestCompletionOrders(t *testing.T) {
	targetEvent := completionEvent{token: 11, result: -int32(zcall.ECANCELED)}
	cancelEvent := completionEvent{token: 22}
	for _, events := range [][2]completionEvent{{targetEvent, cancelEvent}, {cancelEvent, targetEvent}} {
		initial := tempo.Both(completionState{token: 11}, completionState{token: 22})
		state := initial
		target, cancel := state.Parts()
		for i, e := range events {
			previous := state
			state = state.Step(e)
			target, cancel = target.Step(e), cancel.Step(e)
			if state != tempo.Both(target, cancel) {
				t.Fatal("concrete stepping differs from product stepping")
			}
			observed := state.Observe()
			if (observed.Left && observed.Right) != (i == 1) {
				t.Fatal("one completion discharged both obligations")
			}
			if i == 0 && observed.Left == observed.Right {
				t.Fatal("first completion did not discharge exactly its own obligation")
			}
			if i == 0 && previous != initial {
				t.Fatal("Step changed its predecessor")
			}
		}
		if observed := initial.Observe(); observed.Left || observed.Right {
			t.Fatal("initial state was mutated")
		}
		if target.result != targetEvent.result || cancel.result != cancelEvent.result {
			t.Fatal("raw results changed")
		}
		for _, e := range []completionEvent{{token: 33}, {token: 11, result: 123}, {token: 22, result: -1}} {
			if next := state.Step(e); next != state {
				t.Fatal("unrelated or repeated event changed the retired state")
			}
		}
	}
}

func TestRejectedCancelHasNoCompletionObligation(t *testing.T) {
	state := tempo.Both(completionState{token: 11}, completionState{})
	if got := state.Observe(); got.Left || !got.Right {
		t.Fatal("rejected cancellation created a completion obligation")
	}
	if next := state.Step(completionEvent{}); next != state {
		t.Fatal("zero token was treated as an admitted request")
	}
	state = state.Step(completionEvent{token: 11, result: -int32(zcall.ETIME)})
	if got := state.Observe(); !got.Left || !got.Right {
		t.Fatal("target completion did not finish the drain")
	}
}

var observedCompletions [2]completionState

func TestCompletionStepsDoNotAllocate(t *testing.T) {
	events := [2]completionEvent{{token: 22}, {token: 11, result: -int32(zcall.ECANCELED)}}
	allocs := testing.AllocsPerRun(1000, func() {
		state := tempo.Both(completionState{token: 11}, completionState{token: 22})
		target, cancel := state.Parts()
		for _, e := range events {
			target, cancel = target.Step(e), cancel.Step(e)
		}
		state = tempo.Both(target, cancel)
		observedCompletions[0], observedCompletions[1] = state.Parts()
	})
	if allocs != 0 {
		t.Fatalf("completion stepping allocated: %v", allocs)
	}
}

func TestNativeCancellationExample(t *testing.T) {
	main()
}

func BenchmarkCompletionSteps(b *testing.B) {
	events := [2]completionEvent{{token: 22}, {token: 11, result: -int32(zcall.ECANCELED)}}
	b.ReportAllocs()
	for b.Loop() {
		state := tempo.Both(completionState{token: 11}, completionState{token: 22})
		target, cancel := state.Parts()
		for _, e := range events {
			target, cancel = target.Step(e), cancel.Step(e)
		}
		state = tempo.Both(target, cancel)
		observedCompletions[0], observedCompletions[1] = state.Parts()
	}
}

func BenchmarkDirectCompletionSteps(b *testing.B) {
	events := [2]completionEvent{{token: 22}, {token: 11, result: -int32(zcall.ECANCELED)}}
	b.ReportAllocs()
	for b.Loop() {
		target, cancel := completionState{token: 11}, completionState{token: 22}
		for _, e := range events {
			target, cancel = target.Step(e), cancel.Step(e)
		}
		observedCompletions[0], observedCompletions[1] = target, cancel
	}
}
