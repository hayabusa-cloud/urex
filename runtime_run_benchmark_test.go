// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
)

type runtimeRunHarness struct {
	NoopHandler
	rt       *Runtime
	peer     *sock.NetSocket
	bench    *testing.B
	err      error
	data     [32]byte
	received int
	warmup   int
	count    int
	done     int
	sentAt   time.Time
	samples  []int64
}

func newRuntimeRunHarness(t testing.TB, count int) *runtimeRunHarness {
	t.Helper()
	h := &runtimeRunHarness{warmup: 100, count: count, data: [32]byte{1, 2, 3}}
	opts := DefaultRuntimeOptions()
	opts.MaxPendingSends, opts.MaxPendingSendBytes = 8, 1024
	opts.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18
	}}
	rt, err := NewRuntime(h, opts)
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	h.rt = rt
	pair, err := sock.UnixSocketPair()
	if err != nil {
		rt.Stop()
		t.Fatal(err)
	}
	h.peer = pair[1]
	t.Cleanup(func() {
		rt.Stop()
		_ = pair[1].Close()
	})
	// Admit a real nonblocking socket before Run starts its owner loop.
	rt.onAccept(context.Background(), &uring.CQEView{
		Res: pair[0].FD().Raw(), Flags: uring.IORING_CQE_F_MORE,
	}, -1)
	return h
}

func (h *runtimeRunHarness) send() {
	if h.samples != nil {
		h.sentAt = time.Now()
	}
	n, err := h.peer.Write(h.data[:])
	if err != nil {
		h.HandleError(context.Background(), err)
	} else if n != len(h.data) {
		h.HandleError(context.Background(), ErrInvalidParam)
	}
}

func (h *runtimeRunHarness) HandleData(_ context.Context, _ Conn, data []byte) {
	if h.received+len(data) > len(h.data) ||
		!slices.Equal(data, h.data[h.received:h.received+len(data)]) {
		h.HandleError(context.Background(), ErrInvalidParam)
		return
	}
	h.received += len(data)
	if h.received != len(h.data) {
		return
	}
	h.received = 0
	if h.warmup > 0 {
		h.warmup--
		if h.warmup == 0 && h.bench != nil {
			h.bench.ResetTimer()
			h.bench.StartTimer()
		}
	} else {
		if h.samples != nil {
			h.samples[h.done] = time.Since(h.sentAt).Nanoseconds()
		}
		h.done++
		if h.done == h.count {
			if h.bench != nil {
				h.bench.StopTimer()
			}
			h.rt.Stop()
			return
		}
	}
	h.send()
}

func (h *runtimeRunHarness) HandleError(_ context.Context, err error) {
	h.err = err
	h.rt.Stop()
}

func (h *runtimeRunHarness) run(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h.send()
	if err := h.rt.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if h.err != nil || h.done != h.count {
		t.Fatalf("Run: completed=%d want=%d error=%v", h.done, h.count, h.err)
	}
}

func BenchmarkRuntimeRunReady32(b *testing.B) {
	b.StopTimer()
	h := newRuntimeRunHarness(b, b.N)
	h.bench = b
	b.ReportAllocs()
	b.SetBytes(32)
	h.run(b)
}

func TestRuntimeRunReadyLatency(t *testing.T) {
	h := newRuntimeRunHarness(t, 2000)
	h.samples = make([]int64, h.count)
	start := time.Now()
	h.run(t)
	elapsed := time.Since(start)
	slices.Sort(h.samples)
	t.Logf("Run Unix-stream input, 32 bytes, one owner-local closed-loop producer, 100 warm-ups, samples=%d elapsed=%s GOMAXPROCS=%d p50=%dns p99=%dns p99.9=%dns; write-to-callback timing includes clock overhead; no open-loop deadline claim",
		h.count, elapsed, runtime.GOMAXPROCS(0), h.samples[h.count/2],
		h.samples[h.count*99/100], h.samples[h.count*999/1000])
}

func TestRuntimeRunIdleCancellation(t *testing.T) {
	rt := newInternalTestRuntime(t, NoopHandler{})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := rt.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("idle Run = %v, want deadline exceeded", err)
	}
	if !rt.stopComplete {
		t.Fatal("idle cancellation did not finish shutdown")
	}
}

type runtimeTimerHarness struct {
	NoopHandler
	rt      *Runtime
	timer   *timerEntry
	bench   *testing.B
	err     error
	warmup  int
	count   int
	done    int
	due     time.Time
	samples []int64
}

const runtimeTimerGap = 10 * time.Microsecond

func newRuntimeTimerHarness(t testing.TB, count int) *runtimeTimerHarness {
	t.Helper()
	h := &runtimeTimerHarness{warmup: 100, count: count}
	opts := DefaultRuntimeOptions()
	opts.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18
	}}
	rt, err := NewRuntime(h, opts)
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	h.rt = rt
	t.Cleanup(rt.Stop)
	id, err := rt.RegisterTimer(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.timer = rt.timers.timers[id]
	// Match the runtime's idle budget to the one-shot workload below.
	h.timer.interval = runtimeTimerGap
	return h
}

func (h *runtimeTimerHarness) arm() {
	h.due = time.Now().Add(runtimeTimerGap)
	if err := h.timer.fd.ArmDuration(runtimeTimerGap, 0); err != nil {
		h.HandleError(context.Background(), err)
	}
}

func (h *runtimeTimerHarness) HandleTicked(_ context.Context, _ int, now time.Time) bool {
	if h.warmup > 0 {
		h.warmup--
		if h.warmup == 0 && h.bench != nil {
			h.bench.ResetTimer()
			h.bench.StartTimer()
		}
	} else {
		if h.samples != nil {
			h.samples[h.done] = now.Sub(h.due).Nanoseconds()
		}
		h.done++
		if h.done == h.count {
			if h.bench != nil {
				h.bench.StopTimer()
			}
			h.rt.Stop()
			return false
		}
	}
	h.arm()
	return true
}

func (h *runtimeTimerHarness) HandleError(_ context.Context, err error) {
	h.err = err
	h.rt.Stop()
}

func (h *runtimeTimerHarness) run(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h.arm()
	if err := h.rt.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if h.err != nil || h.done != h.count {
		t.Fatalf("timer Run: completed=%d want=%d error=%v", h.done, h.count, h.err)
	}
}

func BenchmarkRuntimeRunTimer10us(b *testing.B) {
	b.StopTimer()
	h := newRuntimeTimerHarness(b, b.N)
	h.bench = b
	b.ReportAllocs()
	h.run(b)
}

func TestRuntimeRunTimerLatency(t *testing.T) {
	h := newRuntimeTimerHarness(t, 2000)
	h.samples = make([]int64, h.count)
	h.run(t)
	slices.Sort(h.samples)
	t.Logf("Run timerfd, 10us one-shot rearm, 100 warm-ups, samples=%d GOMAXPROCS=%d lateness-p50=%dns lateness-p99=%dns lateness-p99.9=%dns; deadline origin precedes timerfd arm syscall; closed-loop measurement",
		h.count, runtime.GOMAXPROCS(0), h.samples[h.count/2],
		h.samples[h.count*99/100], h.samples[h.count*999/1000])
}
