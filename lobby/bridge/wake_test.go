// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import (
	"strconv"
	"testing"

	"code.hybscloud.com/urex/lobby"
)

func stalledClaims(t testing.TB, b *Owner, n int, first lobby.Player) []lobby.Session {
	t.Helper()
	o := b.Origin(0)
	sessions := make([]lobby.Session, n)
	for i := range sessions {
		s, err := o.Claim(first + lobby.Player(i))
		if err != nil || !b.Step(nil) || o.Wake(s) {
			t.Fatal("unread claim", i, err)
		}
		var got lobby.Decision
		if !o.StepReady(func(d lobby.Decision) bool { got = d; return false }) ||
			got != (lobby.Decision{Session: s, Result: lobby.OK}) || o.Runnable() || !o.Pending() {
			t.Fatal("expected only the new answer", got, s)
		}
		sessions[i] = s
	}
	return sessions
}

func TestSessionWake(t *testing.T) {
	b := owner(t, 1, 4, 4)
	o := b.Origin(0)
	s := stalledClaims(t, b, 3, 1)
	if o.StepReady(take) || !o.Wake(s[2]) || !o.Wake(s[0]) || o.Wake(s[2]) {
		t.Fatal("duplicate wake or unsolicited offer")
	}
	// The new arrival joins behind 2 and 0. Session 1 stays asleep.
	fourth, err := o.Claim(4)
	if err != nil || !b.Step(nil) {
		t.Fatal("claim", err)
	}
	for _, want := range []lobby.Session{s[2], s[0], fourth} {
		var got lobby.Session
		if !o.Runnable() || !o.StepReady(func(d lobby.Decision) bool {
			got = d.Session
			return true
		}) || got != want || o.Wake(want) {
			t.Fatal("offer order", got, want)
		}
	}
	if o.Runnable() || !o.Pending() {
		t.Fatal("unrelated wake")
	}
	o.Retire(s[1])
	if !b.Step(nil) || !o.StepReady(take) {
		t.Fatal("retirement")
	}
	replacement := stalledClaims(t, b, 1, 5)[0]
	if replacement.Slot != s[1].Slot || o.Wake(s[1]) || o.Runnable() || !o.Wake(replacement) {
		t.Fatal("stale wake reached a replacement", s[1], replacement)
	}
	o.Stop()
	for b.Step(nil) {
		o.StepReady(take)
	}
	checkOrigin(t, o)
	if !o.Settled() {
		t.Fatal("unsettled claims")
	}
}

func TestWakeLabelReuse(t *testing.T) {
	for _, depth := range []int{1, 2, 3, 64, 65} {
		b := owner(t, 1, depth, depth)
		o := b.Origin(0)
		s := stalledClaims(t, b, depth, 1)
		// The last answer keeps its old mark through exactly depth
		// effective rechecks. Repeat across every label boundary.
		for range depth + 1 {
			for _, want := range s {
				o.Recheck()
				o.Recheck()
				if !o.Runnable() || o.Wake(s[depth-1]) {
					t.Fatal("a turn already due appeared stalled", depth, want)
				}
				var got lobby.Session
				if o.StepReady(func(d lobby.Decision) bool { got = d.Session; return false }) || got != want {
					t.Fatal("refusal changed order", got, want)
				}
			}
		}
		o.Stop()
		for b.Step(nil) {
			o.StepReady(take)
		}
		checkOrigin(t, o)
	}
}

// One hint for the last client. The send queues all remain full.
func wakeCycle(t testing.TB, depth int, all bool) func() {
	t.Helper()
	b := owner(t, 1, depth, depth)
	o := b.Origin(0)
	target := stalledClaims(t, b, depth, 1)[depth-1]
	t.Cleanup(func() {
		o.Stop()
		for b.Step(nil) {
			o.StepReady(take)
		}
		if !o.Settled() {
			t.Fatal("unsettled offers")
		}
	})
	want := 1
	if all {
		want = depth
	}
	var calls int
	var last lobby.Session
	stall := func(d lobby.Decision) bool {
		calls++
		last = d.Session
		return false
	}
	return func() {
		calls = 0
		if all {
			o.Recheck()
		} else if !o.Wake(target) {
			t.Fatal("missed wake")
		}
		for o.Runnable() {
			o.StepReady(stall)
		}
		if calls != want || last != target {
			t.Fatal("wrong offers", calls, last)
		}
	}
}

func TestWakeAllocations(t *testing.T) {
	for _, all := range []bool{false, true} {
		first, reuse := wakeCycle(t, 4, all), wakeCycle(t, 4, all)
		// Give AllocsPerRun a separate warm-up origin.
		run := first
		if n := testing.AllocsPerRun(1, func() { run(); run = reuse }); n != 0 {
			t.Fatal("first wake", n)
		}
		if n := testing.AllocsPerRun(100, reuse); n != 0 {
			t.Fatal("repeated wake", n)
		}
	}
}

func BenchmarkWake(b *testing.B) {
	for _, depth := range []int{1, 64, 4096} {
		for _, mode := range []string{"session", "all"} {
			b.Run(mode+"/"+strconv.Itoa(depth), func(b *testing.B) {
				run := wakeCycle(b, depth, mode == "all")
				b.ReportAllocs()
				for b.Loop() {
					run()
				}
			})
		}
	}
}
