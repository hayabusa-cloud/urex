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
	"code.hybscloud.com/zcall"
)

func BenchmarkRuntimeSend32(b *testing.B) {
	rt := &Runtime{
		handler:     NoopHandler{},
		opts:        RuntimeOptions{MaxPendingSends: 64, MaxPendingSendBytes: 65536},
		connBufs:    make(map[Conn][]byte),
		closing:     make(map[Conn]struct{}),
		sends:       make(map[Conn]*connSendState),
		recvStarter: func(Conn) error { return nil },
		sendStarter: func(Conn) error { return nil },
	}
	ctx := context.Background()
	rt.onAccept(ctx, &uring.CQEView{Res: 42, Flags: uring.IORING_CQE_F_MORE}, -1)
	data := [32]byte{1}
	completion := uring.CQEView{Res: 32}
	b.ReportAllocs()
	b.SetBytes(32)
	for b.Loop() {
		if err := rt.Send(42, data[:]); err != nil {
			b.Fatal(err)
		}
		rt.onSend(ctx, &completion, 42)
	}
}

type runtimeEchoHarness struct {
	NoopHandler
	rt      *Runtime
	peer    uintptr
	written int
	err     error
	data    [32]byte
	reply   [32]byte
}

func (h *runtimeEchoHarness) HandleData(_ context.Context, conn Conn, data []byte) {
	if err := h.rt.Send(conn, data); err != nil && !errors.Is(err, ErrWouldBlock) {
		h.err = err
	}
}

func (h *runtimeEchoHarness) HandleWritten(_ context.Context, _ Conn, n int) { h.written += n }
func (h *runtimeEchoHarness) HandleError(_ context.Context, err error)       { h.err = err }

func newRuntimeEchoHarness(t testing.TB) *runtimeEchoHarness {
	t.Helper()
	h := &runtimeEchoHarness{data: [32]byte{1, 2, 3}}
	opts := DefaultRuntimeOptions()
	opts.MaxPendingSends = 64
	opts.MaxPendingSendBytes = 65536
	opts.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries = uring.EntriesPico
		o.LockedBufferMem = 1 << 18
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
	h.peer = uintptr(pair[1].FD().Raw())
	t.Cleanup(func() {
		rt.Stop()
		_ = pair[1].Close()
	})
	if err := rt.Start(context.Background()); err != nil {
		_ = pair[0].Close()
		t.Fatal(err)
	}
	// Transfer the real socket to the runtime's ordinary admission/read path.
	rt.onAccept(context.Background(), &uring.CQEView{
		Res: pair[0].FD().Raw(), Flags: uring.IORING_CQE_F_MORE,
	}, -1)
	for range 100 {
		if err := h.roundTrip(); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *runtimeEchoHarness) roundTrip() error {
	want := h.written + len(h.data)
	for offset := 0; offset < len(h.data); {
		n, errno := zcall.Write(h.peer, h.data[offset:])
		if errno != 0 {
			return zcall.Errno(errno)
		}
		offset += int(n)
	}
	for h.written < want {
		if err := h.rt.Poll(); err != nil && !errors.Is(err, ErrWouldBlock) {
			return err
		}
		if h.err != nil {
			return h.err
		}
	}
	for offset := 0; offset < len(h.reply); {
		n, errno := zcall.Read(h.peer, h.reply[offset:])
		if errno != 0 {
			return zcall.Errno(errno)
		}
		if n == 0 {
			return ErrClosed
		}
		offset += int(n)
	}
	if h.reply != h.data {
		return ErrInvalidParam
	}
	return nil
}

func BenchmarkRuntimeEcho32(b *testing.B) {
	h := newRuntimeEchoHarness(b)
	b.ReportAllocs()
	b.SetBytes(32)
	for b.Loop() {
		if err := h.roundTrip(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRuntimeEchoLatency(t *testing.T) {
	h := newRuntimeEchoHarness(t)
	const samples = 10000
	latencies := make([]int64, samples)
	start := time.Now()
	for i := range latencies {
		before := time.Now()
		if err := h.roundTrip(); err != nil {
			t.Fatal(err)
		}
		latencies[i] = time.Since(before).Nanoseconds()
	}
	duration := time.Since(start)
	slices.Sort(latencies)
	t.Logf("Unix-stream echo, 32 bytes, one closed-loop client, 100 warm-ups, samples=%d duration=%s achieved=%.0f/s GOMAXPROCS=%d p50=%dns p99=%dns p99.9=%dns; timing includes clock overhead", samples, duration, samples/duration.Seconds(), runtime.GOMAXPROCS(0), latencies[samples/2], latencies[samples*99/100], latencies[samples*999/1000])
}
