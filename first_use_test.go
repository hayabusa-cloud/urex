// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"runtime"
	"testing"
)

// FirstUseAllocs measures one call with GOMAXPROCS=1. AllocsPerRun's warm-up
// leaves the fixture untouched so its first operation is the measured call.
func FirstUseAllocs(f func()) float64 {
	warmup := true
	return testing.AllocsPerRun(1, func() {
		if warmup {
			warmup = false
			return
		}
		f()
	})
}

var firstUseSink *[64]byte

func TestFirstUseAllocs(t *testing.T) {
	previous := runtime.GOMAXPROCS(0)
	var calls, procs int
	n := FirstUseAllocs(func() {
		calls++
		procs = runtime.GOMAXPROCS(0)
		if calls == 1 {
			firstUseSink = new([64]byte)
		}
	})
	firstUseSink = nil
	if calls != 1 || n != 1 {
		t.Fatalf("first use ran %d times and counted %v allocations, want one of each", calls, n)
	}
	if restored := runtime.GOMAXPROCS(0); procs != 1 || restored != previous {
		t.Fatalf("GOMAXPROCS before, during and after measurement: %d, %d, %d", previous, procs, restored)
	}
}
