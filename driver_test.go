// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func driverRuntime(t *testing.T, h urex.Handler) *urex.Runtime {
	t.Helper()
	o := urex.DefaultRuntimeOptions()
	o.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	r, err := urex.NewRuntime(h, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDriverBoundedWakeDeadlineAndStop(t *testing.T) {
	var d *urex.Driver
	steps, stopped := 0, 0
	var due time.Time
	d, _ = urex.NewDriver(urex.DriverOptions{
		Step: func(now time.Time, stopping bool) urex.DriverState {
			steps++
			if stopping {
				return urex.DriverState{Retired: true}
			}
			switch steps {
			case 1:
				_ = d.Wake() // The returned blocked state must not lose this wake.
			case 3:
				due = now.Add(5 * time.Millisecond)
				return urex.DriverState{Deadline: due}
			case 4:
				if now.Before(due) {
					t.Error("early deadline")
				}
			}
			return urex.DriverState{}
		},
		Stop: func() { stopped++ },
	})
	// Duplicate graph reachability registers one driver, and suppressed Stop
	// delivery cannot suppress its mandatory retirement callback.
	h := urex.StopMiddleware(func(urex.Handler) func(context.Context) { return func(context.Context) {} })(urex.Apply(urex.NoopHandler{}, d.Middleware(), d.Middleware()))
	r := driverRuntime(t, h)
	for want := 1; want <= 2; want++ {
		if err := r.Poll(); err != nil || steps != want {
			t.Fatalf("step %d: %d, %v", want, steps, err)
		}
	}
	for range 20 {
		if err := r.Poll(); err != urex.ErrWouldBlock {
			t.Fatalf("blocked: %v", err)
		}
	}
	if steps != 2 {
		t.Fatalf("busy service: %d", steps)
	}
	_ = d.Wake()
	_ = d.Wake()
	if err := r.Poll(); err != nil || steps != 3 {
		t.Fatalf("coalesced wake: %d %v", steps, err)
	}
	// Poll can cross the deadline before sampling the clock for Step.
	start := time.Now()
	err := r.Poll()
	if err == urex.ErrWouldBlock && steps == 3 && start.Before(due) {
		time.Sleep(time.Until(due))
		err = r.Poll()
	}
	if err != nil || steps != 4 {
		t.Fatalf("due: %d %v", steps, err)
	}
	if err := r.Shutdown(); err != nil || steps != 5 || stopped != 1 {
		t.Fatalf("stop: %d %d %v", steps, stopped, err)
	}
	if err := d.Wake(); err != urex.ErrClosed {
		t.Fatalf("retired wake: %v", err)
	}
	if err := r.Shutdown(); err != nil || stopped != 1 {
		t.Fatal("repeated stop")
	}
}

func TestDriverSharedByEmbeddedHandlers(t *testing.T) {
	type root struct {
		*urex.ServeMux
		*urex.Driver
	}
	type alias struct {
		publicRuntimeBinder
		*urex.Driver
	}
	steps := 0
	d, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
		if stopping {
			return urex.DriverState{Retired: true}
		}
		steps++
		return urex.DriverState{Ready: true}
	}})
	if err != nil {
		t.Fatal(err)
	}
	mux := new(urex.ServeMux)
	mux.Handle(&alias{Driver: d})
	r := driverRuntime(t, d.Middleware()(&root{mux, d}))
	for want := 1; want <= 2; want++ {
		late := &alias{Driver: d}
		mux.Handle(late)
		if late.BoundRuntime() != r {
			t.Fatal("shared driver prevented late handler binding")
		}
		if err := r.Poll(); err != nil || steps != want {
			t.Fatalf("poll %d: steps=%d err=%v", want, steps, err)
		}
	}
}

func TestDriverDrainRequiresResidualRetirement(t *testing.T) {
	returned, stopping := false, false
	d, _ := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stop bool) urex.DriverState {
		stopping = stop
		return urex.DriverState{Retired: stop && returned}
	}})
	r := driverRuntime(t, d.Middleware()(urex.NoopHandler{}))
	if err := r.Shutdown(); err != urex.ErrDrainTimeout || !stopping {
		t.Fatalf("premature shutdown: %v", err)
	}
	returned = true
	if err := d.Wake(); err != nil {
		t.Fatal(err)
	}
	if err := r.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestDriverRejectsInvalidAndLateBinding(t *testing.T) {
	if d, err := urex.NewDriver(urex.DriverOptions{}); d != nil || err != urex.ErrInvalidParam {
		t.Fatal("nil step")
	}
	if r, err := urex.NewRuntime(new(urex.Driver).Middleware()(urex.NoopHandler{}), urex.RuntimeOptions{}); r != nil || err != urex.ErrInvalidHandlerGraph {
		t.Fatal("invalid graph accepted")
	}
	mux := new(urex.ServeMux)
	r := driverRuntime(t, mux)
	d, _ := urex.NewDriver(urex.DriverOptions{Step: func(time.Time, bool) urex.DriverState { return urex.DriverState{Retired: true} }})
	func() {
		defer func() {
			if got := recover(); got != urex.ErrInvalidHandlerGraph {
				t.Fatalf("late driver binding: %v", got)
			}
		}()
		mux.HandleAny(d.Middleware()(urex.NoopHandler{}))
	}()
	if err := r.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestDriverCanRequestShutdownFromStep(t *testing.T) {
	var r *urex.Runtime
	steps, stops := 0, 0
	d, err := urex.NewDriver(urex.DriverOptions{
		Step: func(_ time.Time, stopping bool) urex.DriverState {
			steps++
			if stopping {
				return urex.DriverState{Retired: true}
			}
			if err := r.Shutdown(); err != urex.ErrWouldBlock {
				t.Errorf("callback shutdown: %v", err)
			}
			return urex.DriverState{}
		}, Stop: func() { stops++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	r = driverRuntime(t, d.Middleware()(urex.NoopHandler{}))
	if err := r.Poll(); err != nil || steps != 2 || stops != 1 {
		t.Fatalf("shutdown service: steps=%d stops=%d err=%v", steps, stops, err)
	}
	if err := r.Poll(); err != urex.ErrClosed {
		t.Fatalf("poll after shutdown: %v", err)
	}
}

func TestRuntimePollDeferredShutdown(t *testing.T) {
	for _, finish := range []string{"poll", "shutdown"} {
		t.Run(finish, func(t *testing.T) {
			var rt *urex.Runtime
			var released bool
			var cleanupSteps, stopCalls int
			h := new(urex.ServeMux)
			h.OnStop(func(context.Context) { stopCalls++ })
			h.OnError(func(_ context.Context, err error) { t.Errorf("HandleError: %v", err) })
			d, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
				if !stopping {
					if err := rt.Shutdown(); err != urex.ErrWouldBlock {
						t.Errorf("callback Shutdown = %v", err)
					}
					return urex.DriverState{}
				}
				cleanupSteps++
				return urex.DriverState{Ready: cleanupSteps == 1, Retired: released}
			}})
			if err != nil {
				t.Fatal(err)
			}
			rt = driverRuntime(t, d.Middleware()(h))
			t.Cleanup(func() { released = true; _ = d.Wake() })
			for want := 1; want <= 2; want++ {
				if err := rt.Poll(); err != nil || cleanupSteps != want || stopCalls != 0 {
					t.Fatalf("Poll = %v, cleanup steps = %d, stops = %d, want step %d", err, cleanupSteps, stopCalls, want)
				}
			}
			if err := rt.Poll(); err != urex.ErrWouldBlock || cleanupSteps != 2 {
				t.Fatalf("idle retirement Poll = %v, cleanup steps = %d", err, cleanupSteps)
			}
			released = true
			if err := d.Wake(); err != nil {
				t.Fatal(err)
			}
			if finish == "poll" {
				err = rt.Poll()
			} else {
				err = rt.Shutdown()
			}
			if err != nil || cleanupSteps != 3 || stopCalls != 1 {
				t.Fatalf("finish = %v, cleanup steps = %d, stops = %d", err, cleanupSteps, stopCalls)
			}
			if err := rt.Poll(); err != urex.ErrClosed {
				t.Fatalf("terminal Poll = %v", err)
			}
		})
	}
}
