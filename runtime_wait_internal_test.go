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

func TestRuntimeWaitDeadlineKeepsBackoffProgress(t *testing.T) {
	var wait runtimeWait
	for range 15 {
		wait.wait()
	}
	// A deadline inside the nominal delay's positive jitter envelope must
	// select the bounded sleep, even though the unjittered delay would fit.
	wait.backoff.SetBase(time.Millisecond)
	wait.backoff.SetMax(time.Millisecond)
	wait.waitUntil(time.Now().Add(1050 * time.Microsecond))
	if wait.backoff.Block() != 1 {
		t.Fatal("deadline-clipped sleep advanced backoff")
	}
	if n := testing.AllocsPerRun(100, func() {
		wait.waitUntil(time.Unix(0, 0))
	}); n != 0 {
		t.Fatalf("expired deadline allocations=%g", n)
	}
	if wait.backoff.Block() != 1 {
		t.Fatal("expired deadline advanced backoff")
	}
	wait.backoff.SetBase(time.Nanosecond)
	wait.backoff.SetMax(time.Nanosecond)
	wait.waitUntil(time.Now().Add(time.Hour))
	if wait.backoff.Block() != 2 {
		t.Fatal("ordinary bounded sleep did not advance backoff")
	}
}

func TestRuntimeIdleDeadline(t *testing.T) {
	rt := &Runtime{ctx: context.Background(), timers: newTimerState()}
	if !rt.idleDeadline().IsZero() {
		t.Fatal("idle runtime invented a deadline")
	}
	rt.timers.timers[1] = &timerEntry{interval: time.Hour}
	rt.timers.timers[2] = &timerEntry{interval: time.Minute}
	before := time.Now()
	deadline := rt.idleDeadline()
	after := time.Now()
	if deadline.Before(before.Add(time.Minute)) || deadline.After(after.Add(time.Minute)) {
		t.Fatal("timer budget did not select the shortest registered period")
	}
	ctx, cancel := context.WithDeadline(context.Background(), before.Add(time.Second))
	defer cancel()
	rt.ctx = ctx
	if got := rt.idleDeadline(); !got.Equal(before.Add(time.Second)) {
		t.Fatalf("context deadline=%v, got %v", before.Add(time.Second), got)
	}
}

func TestRuntimeWaitStages(t *testing.T) {
	var wait runtimeWait
	wait.backoff.SetBase(time.Nanosecond)
	wait.backoff.SetMax(time.Nanosecond)
	for range 2 {
		for range 15 {
			if wait.spin.WillYield() {
				t.Fatal("pause phase ended early")
			}
			wait.wait()
			if wait.backoff.Block() != 1 {
				t.Fatal("short idle wait advanced the sleep backoff")
			}
		}
		if !wait.spin.WillYield() {
			t.Fatal("pause phase did not reach its bounded end")
		}
		for range 4 {
			wait.wait()
			if !wait.spin.WillYield() {
				t.Fatal("external backoff restarted spinning without progress")
			}
		}
		if wait.backoff.Block() != 3 {
			t.Fatalf("sleep backoff block = %d, want 3", wait.backoff.Block())
		}
		wait.reset()
		if wait.spin.WillYield() || wait.backoff.Block() != 1 {
			t.Fatal("progress did not reset both wait stages")
		}
	}
}

func TestRuntimeWaitNoAllocs(t *testing.T) {
	t.Run("pause", func(t *testing.T) {
		var wait runtimeWait
		if n := testing.AllocsPerRun(1000, func() {
			wait.reset()
			for range 15 {
				wait.wait()
			}
		}); n != 0 {
			t.Fatalf("pause phase allocations = %v, want 0", n)
		}
	})
	t.Run("backoff", func(t *testing.T) {
		var wait runtimeWait
		wait.backoff.SetBase(time.Nanosecond)
		wait.backoff.SetMax(time.Nanosecond)
		for range 15 {
			wait.wait()
		}
		if n := testing.AllocsPerRun(100, func() { wait.wait() }); n != 0 {
			t.Fatalf("warmed backoff allocations = %v, want 0", n)
		}
	})
}
