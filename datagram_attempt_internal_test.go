// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"bytes"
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

func TestPacketWireSubmitPressure(t *testing.T) {
	h := newPacketWireHarness(t, true)
	p := h.host
	spare := h.rt.ring.ExtSQE()
	if spare == nil {
		t.Fatal("missing submission context")
	}
	holdSpareContexts(t, h.rt.backend)

	// RX has a dedicated context. Refuse the echo, then take the only
	// available context again between the readiness check and the retry.
	echo := p.options.OnPacket
	var packet Packet
	p.options.OnPacket = func(v PacketView) {
		p.options.OnPacket = echo
		echo(v)
		h.rt.ring.PutExtSQE(spare)
		packet = h.pending
		if packet == (Packet{}) || p.txToken != 0 || p.waitKind != PacketWaitSubmit {
			t.Error("refused echo did not park")
		}
	}
	wakes := 0
	writable := p.options.OnWritable
	p.options.OnWritable = func(w PacketWait, err error) {
		wakes++
		if wakes == 1 {
			ctx := h.rt.ring.ExtSQE()
			if ctx == nil {
				t.Fatal("missing context at wake")
			}
			defer h.rt.ring.PutExtSQE(ctx)
		}
		writable(w, err)
		if wakes == 1 && (h.pending != packet || p.txToken != 0 || p.waitKind != PacketWaitSubmit) {
			t.Error("advisory wake lost the sealed packet or its successor wait")
		}
	}
	h.cycle()
	if h.finished != 1 || !bytes.Equal(h.in.data, h.out.data) {
		t.Fatalf("echo after pressure: finished=%d payload=%q", h.finished, h.in.data)
	}
	if wakes < 3 || h.pending != (Packet{}) || p.waitKind != 0 || p.outstanding != 0 {
		t.Fatalf("unsettled echo: wakes=%d wait=%d outstanding=%d", wakes, p.waitKind, p.outstanding)
	}
}

func TestPacketWireAttemptResults(t *testing.T) {
	for _, tc := range []struct {
		res   int32
		retry bool
		err   error
	}{
		{-int32(zcall.EAGAIN), true, nil},
		{-int32(zcall.EINTR), true, nil},
		{-int32(zcall.EMSGSIZE), false, zcall.Errno(zcall.EMSGSIZE)},
		{0, false, io.ErrShortWrite},
		{2, false, io.ErrShortWrite},
	} {
		p, a := attemptState(t)
		h := &packetWireHarness{host: p}
		p.options.OnAttempt, p.options.OnWritable = h.attempt, h.writable
		w, err := p.WaitWritable(PacketWaitSubmit)
		if err != nil {
			t.Fatal(err)
		}
		p.complete(packetSend, &uring.ExtCQE{Res: tc.res})
		pending := h.pending != (Packet{})
		if _, valid := a.Observe(); valid || h.err != tc.err || h.finished != 0 || pending != tc.retry {
			t.Fatalf("result %d: valid=%t err=%v finished=%d pending=%v", tc.res, valid, h.err, h.finished, h.pending)
		}
		if tc.retry {
			if p.waitGeneration != w.generation || !p.notifyWait(ErrClosed) || h.err != ErrClosed || h.pending != (Packet{}) {
				t.Fatalf("result %d: retry did not retire with its original wait", tc.res)
			}
		}
		if p.outstanding != 0 {
			t.Fatalf("result %d: leaked packet", tc.res)
		}
	}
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

func TestPacketAttemptRetryWithoutWait(t *testing.T) {
	for _, closeEarly := range []bool{false, true} {
		name := "deliver"
		if closeEarly {
			name = "close-before-completion"
		}
		t.Run(name, func(t *testing.T) {
			h := newPacketWireHarness(t, true)
			p := h.host
			p.options.OnWritable, p.options.OnAttempt = nil, nil
			var received bool
			p.options.OnPacket = func(v PacketView) { received = string(v.Bytes()) == "retry" }
			d, err := p.Borrow(5)
			if err != nil {
				t.Fatal(err)
			}
			copy(d.Bytes(), "retry")
			packet, err := d.Commit(5, DatagramPath{Peer: p.LocalAddr()})
			if err != nil {
				t.Fatal(err)
			}
			// Model the first target at completion so the retry is the only send on the wire.
			first := PacketAttempt{published: packet.sealed}
			p.records[d.slot].phase = packetAttemptLive
			p.head, p.tail, p.txToken = d.slot, d.slot, 1
			p.complete(packetSend, &uring.ExtCQE{Res: -int32(zcall.EAGAIN)})
			s, ok := first.Observe()
			if !ok || !s.Done || !s.Released || s.Err != ErrWouldBlock || s.TargetErr != zcall.Errno(zcall.EAGAIN) || s.Written != 0 {
				t.Fatalf("first send: %+v", s)
			}
			packet, err = first.Recover()
			if err != nil {
				t.Fatal(err)
			}
			if p.pumpAttempts() || p.txToken != 0 {
				t.Fatal("idle owner published TX without a producer")
			}
			spare := h.rt.ring.ExtSQE()
			if spare == nil {
				t.Fatal("expected one available request context")
			}
			holdSpareContexts(t, h.rt.backend)
			_, err = p.TrySubmit(packet)
			h.rt.ring.PutExtSQE(spare)
			if err != ErrWouldBlock || !p.txPoll {
				_ = packet.Return()
				t.Fatalf("refused offer lost the packet or readiness evidence: %v", err)
			}
			a, err := p.TrySubmit(packet)
			if err != nil {
				_ = packet.Return()
				t.Fatalf("fresh offer after EAGAIN: %v", err)
			}
			if closeEarly {
				p.Close()
				h.rt.pumpDatagrams() // Service close while the send CQE is still unobserved.
				s, _ := a.Observe()
				if !s.Done || s.Err != ErrClosed || s.Released {
					t.Fatalf("close before target completion: %+v", s)
				}
			}
			pollNativeUntil(t, h.rt, func() bool {
				s, _ := a.Observe()
				return s.Released && (closeEarly || received)
			})
			s, ok = a.Observe()
			if !ok || !s.Done || !s.Released || (!closeEarly && (s.Err != nil || s.TargetErr != nil || s.Written != 5)) {
				t.Fatalf("retried target: %+v", s)
			}
			if err := a.Return(); err != nil {
				t.Fatal(err)
			}
		})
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
	p.options.OnWritable = h.writable
	h.cycle() // Scoped poll cancellation left the shared UDP host usable.
}
