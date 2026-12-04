//go:build linux

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func TestRun(t *testing.T) {
	rt := newTestRuntime(t, urex.NewEchoHandler(nil))
	if err := run(rt); err != nil {
		t.Fatalf("clean deadline: %v", err)
	}
}

func TestRunReportsIncompleteShutdown(t *testing.T) {
	var released bool
	driver, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
		return urex.DriverState{Retired: stopping && released}
	}})
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntime(t, driver.Middleware()(urex.NewEchoHandler(nil)))
	t.Cleanup(func() {
		released = true
		if err := driver.Wake(); err != nil {
			t.Error(err)
		}
	})
	err = run(rt)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, urex.ErrDrainTimeout) {
		t.Fatalf("run = %v, want deadline and drain timeout", err)
	}
}

func newTestRuntime(t *testing.T, handler urex.Handler) *urex.Runtime {
	t.Helper()
	rt, err := urex.NewRuntime(handler, urex.DefaultRuntimeOptions())
	if err != nil {
		if errors.Is(err, uring.ErrNotSupported) || errors.Is(err, uring.ErrPermission) {
			t.Skipf("example runtime unavailable: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	return rt
}
