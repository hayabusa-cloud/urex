// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Command temporal-completion tracks a timeout and its cancellation separately.
package main

import (
	"fmt"
	"log"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

// Backend.Poll has already copied these facts out of the borrowed CQE context.
// This event contains no buffer, pointer, or resource ownership.
type completionEvent struct {
	token  takt.Token
	result int32
}

// Each admitted one-shot request has its own terminal observation obligation.
// A zero token means submission was not accepted; no CQE is then owed.
// The caller keeps the actual ring and resources outside this copyable state.
type completionState struct {
	token  takt.Token
	seen   bool
	result int32
}

// Observe reports whether this request has no remaining completion obligation.
func (s completionState) Observe() bool { return s.token == 0 || s.seen }

// Step describes an observed completion; it neither performs I/O nor releases
// anything. Unrelated events and repeats leave the first result unchanged.
func (s completionState) Step(e completionEvent) completionState {
	if s.token != 0 && e.token == s.token && !s.seen {
		s.seen, s.result = true, e.result
	}
	return s
}

func main() {
	opts := urex.DefaultBackendOptions()
	opts.MaxCompletions = 2
	opts.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries = uring.EntriesPico
		o.LockedBufferMem = 256 * 1024
		o.ReadBufferSize = 4096
		o.ReadBufferNum = 8
	}}
	b, err := urex.NewBackend(opts)
	if err != nil {
		log.Fatal(err)
	}

	targetToken, err := b.Submit(urex.TimeoutOp{Duration: 100 * time.Millisecond})
	if err != nil {
		_ = b.Ring().Stop() // No request was admitted.
		log.Fatal(err)
	}
	cancelToken, cancelErr := b.Submit(urex.CancelOp{Target: targetToken})
	// On rejected cancellation admission, cancelToken is zero. The target still
	// needs draining and can finish by itself when the timeout expires.
	state := tempo.Both(completionState{token: targetToken}, completionState{token: cancelToken})

	// Parts retains concrete types, so the owner loop can call Step directly.
	// The two states consume the same events but keep independent observations:
	//
	//   target CQE -> target observed
	//   cancel CQE -> cancel observed
	//   both observed (or never admitted) -> caller may stop the ring
	target, cancel := state.Parts()
	var completions [2]urex.Completion
	var backoff iox.Backoff
	for !target.Observe() || !cancel.Observe() {
		n, err := b.Poll(completions[:])
		if err != nil {
			// This command exits on a fatal polling error; it must not call Stop
			// while requests may still be live. A service must retain that owner.
			log.Fatal(err)
		}
		if n == 0 {
			backoff.Wait()
			continue
		}
		backoff.Reset()
		for i := range n {
			c := completions[i]
			// These two operations are one-shot. Negative results still discharge
			// their own completion obligation; cancel success does not discharge
			// the target's obligation. No token is reused in this example.
			e := completionEvent{token: c.Token, result: c.Value.Res}
			target = target.Step(e)
			cancel = cancel.Step(e)
		}
	}

	if err := b.Ring().Stop(); err != nil {
		log.Fatal(err)
	}
	if cancelErr != nil {
		log.Fatal(cancelErr) // Report admission failure after draining the target.
	}
	// Cancellation can lose the race. TimeoutOp can also finish after its
	// completion count is reached; preserve the actual result in every case.
	if target.result != 0 && target.result != -int32(zcall.ETIME) && target.result != -int32(zcall.ECANCELED) {
		log.Fatalf("unexpected timeout result: %d", target.result)
	}
	if cancel.result != 0 && cancel.result != -int32(zcall.ENOENT) && cancel.result != -int32(zcall.EALREADY) {
		log.Fatalf("unexpected cancellation result: %d", cancel.result)
	}
	state = tempo.Both(target, cancel)
	fmt.Printf("drained: %v; target result: %d; cancel result: %d\n", state.Observe(), target.result, cancel.result)
}
