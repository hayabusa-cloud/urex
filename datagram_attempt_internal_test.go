// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"io"
	"testing"
	"time"

	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

// These transition checks corroborate rare CQE orders and errors. Native UDP
// tests separately exercise actual submission, cancellation and retirement.
func attemptState(t *testing.T) (*Datagrams, PacketAttempt) {
	t.Helper()
	p := packetState(t)
	r := packetRecordForTest(t, p, 4)
	p.options.Attempts = true
	p.records[p.head].phase = packetAttemptLive
	p.records[p.head].publishedAt = time.Now()
	p.txToken = 11
	return p, PacketAttempt{published: r.queued}
}

func TestPacketAttemptTerminalControls(t *testing.T) {
	for _, result := range []int32{-int32(zcall.EAGAIN), -int32(zcall.EINTR), -int32(zcall.EMSGSIZE), 2, 4} {
		p, a := attemptState(t)
		p.complete(packetSend, &uring.ExtCQE{Res: result})
		s, ok := a.Observe()
		if !ok || !s.Done || !s.Released || s.Written != max(0, int(result)) || p.head != -1 || p.txToken != 0 {
			t.Fatalf("result %d: %+v", result, s)
		}
		var want error
		if result < 0 {
			want = zcall.Errno(-result)
		} else if result != 4 {
			want = io.ErrShortWrite
		}
		logical := want
		if result == -int32(zcall.EAGAIN) {
			logical = ErrWouldBlock
		}
		if s.Err != logical || s.TargetErr != want || p.txPoll != (result == -int32(zcall.EAGAIN)) {
			t.Fatalf("target %d: %+v", result, s)
		}
		packet, err := a.Recover()
		if err != nil || packet.Return() != nil {
			t.Fatalf("recovery: %v", err)
		}
	}
}

func TestPacketAttemptCanceledLateProgress(t *testing.T) {
	p, a := attemptState(t)
	if err := a.Cancel(); err != nil {
		t.Fatal(err)
	}
	p.complete(packetSend, &uring.ExtCQE{Res: 4})
	s, _ := a.Observe()
	if !s.Released || !s.Done || s.Err != ErrClosed || s.TargetErr != nil || s.Written != 4 {
		t.Fatalf("canceled late success: %+v", s)
	}
}

func TestPacketAttemptTargetCancelIdentityOrders(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		p, a := attemptState(t)
		b, err := NewBackend(BackendOptions{Options: []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}})
		if err != nil {
			t.Fatal(err)
		}
		p.runtime.backend, p.runtime.ring = b, b.ring
		p.runtime.packetRoutes = newBoundedTokenRouteTable[packetRoute](4)
		target, cancel := b.ring.ExtSQE(), b.ring.ExtSQE()
		p.txToken, p.txCancel = tokenFromContext(uring.PackExtended(target)), tokenFromContext(uring.PackExtended(cancel))
		storeToken(target, p.txToken)
		storeToken(cancel, p.txCancel)
		p.remember(p.txToken, packetSend)
		p.remember(p.txCancel, packetCancelWrite)
		if err := a.Cancel(); err != nil {
			t.Fatal(err)
		}
		first, second := uring.ExtCQE{Ext: target, Res: 4}, uring.ExtCQE{Ext: cancel, Res: -int32(zcall.ENOENT)}
		if cancelFirst {
			first, second = second, first
		}
		p.runtime.handleExtCQE(context.Background(), &first)
		s, _ := a.Observe()
		if cancelFirst {
			if s.Released || p.txToken == 0 {
				t.Fatal("cancel released target loan")
			}
		} else {
			if !s.Released || p.txRetired != target || p.txCancel == 0 {
				t.Fatal("target identity reused before cancel")
			}
		}
		p.runtime.handleExtCQE(context.Background(), &second)
		s, _ = a.Observe()
		if !s.Released || s.TargetErr != nil || s.Err != ErrClosed || s.Written != 4 || p.txRetired != nil || p.txToken != 0 || p.txCancel != 0 {
			t.Fatalf("pair settlement: %+v", s)
		}
		if err := a.Return(); err != nil {
			t.Fatal(err)
		}
		if err := b.ring.Stop(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPacketWaitReadinessGeneration(t *testing.T) {
	p, a := attemptState(t)
	p.complete(packetSend, &uring.ExtCQE{Res: -int32(zcall.EAGAIN)})
	if err := a.Return(); err != nil {
		t.Fatal(err)
	}
	wakes := 0
	p.options.OnWritable = func(PacketWait, error) { wakes++ }
	w, err := p.WaitWritable(PacketWaitSubmit)
	if err != nil {
		t.Fatal(err)
	}
	p.txToken, p.txWaitGeneration = 12, w.generation
	if err := w.Cancel(); err != nil || !p.txCancelWanted {
		t.Fatal("wait cancel did not retire poll")
	}
	v, err := p.WaitWritable(PacketWaitSubmit)
	if err != nil {
		t.Fatal(err)
	}
	p.complete(packetWriteReady, &uring.ExtCQE{Res: -int32(zcall.ECANCELED)})
	if wakes != 0 || p.waitGeneration != v.generation || p.waitKind != PacketWaitSubmit || !p.txPoll {
		t.Fatal("old poll notified or cleared successor")
	}
	p.txToken, p.txWaitGeneration = 13, v.generation
	p.txCancelWanted = false
	p.complete(packetWriteReady, &uring.ExtCQE{Res: int32(zcall.POLLOUT)})
	if p.txPoll || wakes != 0 {
		t.Fatal("readiness skipped capacity recheck")
	}
	if err := v.Cancel(); err != nil {
		t.Fatal(err)
	}
}

func TestPacketWaitNativeReadinessCancellation(t *testing.T) {
	h := newPacketWireHarness(t, true)
	p := h.host
	wakes := 0
	var observed PacketWait
	p.options.OnWritable = func(w PacketWait, err error) {
		wakes++
		observed = w
		if err != nil {
			t.Error(err)
		}
	}
	// Enter the post-EAGAIN state, then exercise actual poll and cancel SQEs.
	// TerminalControls checks the CQE-to-readiness-state transition separately.
	p.txPoll = true
	w, err := p.WaitWritable(PacketWaitSubmit)
	if err != nil || !p.pumpAttempts() || p.txToken == 0 {
		t.Fatalf("poll publication: %v", err)
	}
	if err := w.Cancel(); err != nil {
		t.Fatal(err)
	}
	if !p.pumpAttempts() || p.txCancel == 0 {
		t.Fatal("poll cancellation not published")
	}
	v, err := p.WaitWritable(PacketWaitSubmit)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Second)
	for wakes == 0 && time.Now().Before(until) {
		if err := h.rt.Poll(); err != nil && err != ErrWouldBlock {
			t.Fatal(err)
		}
	}
	if wakes != 1 || observed != v || p.txToken != 0 || p.txCancel != 0 || p.txRetired != nil {
		t.Fatalf("successor wake: count=%d target=%v cancel=%v", wakes, p.txToken, p.txCancel)
	}
	h.cycle() // Scoped poll cancellation left the shared UDP host usable.
}
