// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func sealPacket(t *testing.T, p *urex.Datagrams, peer *net.UDPConn, data []byte) urex.Packet {
	t.Helper()
	d, err := p.Borrow(len(data))
	if err != nil {
		t.Fatal(err)
	}
	copy(d.Bytes(), data)
	packet, err := d.Commit(len(data), urex.DatagramPath{Peer: peer.LocalAddr().(*net.UDPAddr).AddrPort()})
	if err != nil {
		t.Fatal(err)
	}
	return packet
}

func TestPacketAttemptPublicationRecoveryAndIdentity(t *testing.T) {
	for _, network := range []string{"udp4", "udp6"} {
		t.Run(network, func(t *testing.T) {
			notified := 0
			rt, p, peer, _ := packetFixture(t, network, urex.DatagramOptions{Attempts: true, Records: 1,
				OnAttempt: func(a urex.PacketAttempt) { notified++ },
			})
			for _, data := range [][]byte{nil, []byte("immutable packet")} {
				packet := sealPacket(t, p, peer, data)
				if _, err := p.TrySend(packet); err != urex.ErrInvalidParam {
					t.Fatalf("mixed writer: %v", err)
				}
				a, err := p.TrySubmit(packet)
				if err != nil {
					t.Fatal(err)
				}
				s, ok := a.Observe()
				if !ok || s.Done || s.Released || s.PublishedAt.IsZero() || !s.ObservedAt.IsZero() {
					t.Fatalf("publication: %+v", s)
				}
				if err := packet.Return(); err != urex.ErrClosed {
					t.Fatal("accepted packet still owned by caller")
				}
				if _, err := a.Recover(); err != urex.ErrWouldBlock {
					t.Fatal("live loan recovered")
				}
				if err := a.Return(); err != urex.ErrWouldBlock {
					t.Fatal("live loan returned")
				}
				pollLifetimeUntil(t, rt, func() bool { s, _ = a.Observe(); return s.Released })
				if !s.Done || s.Err != nil || s.TargetErr != nil || s.Written != len(data) || s.ObservedAt.Before(s.PublishedAt) {
					t.Fatalf("target: %+v", s)
				}
				before := notified
				if err := a.Cancel(); err != nil {
					t.Fatalf("cancel after release: %v", err)
				}
				if got, ok := a.Observe(); !ok || got != s || notified != before {
					t.Fatalf("late cancel changed result or notified again: %+v, notifications = %d", got, notified)
				}
				recovered, err := a.Recover()
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := a.Observe(); ok || a.Cancel() != urex.ErrClosed || packet.Return() != urex.ErrClosed {
					t.Fatal("stale capability survived recovery")
				}
				b, err := p.TrySubmit(recovered)
				if err != nil || a == b {
					t.Fatalf("fresh retry identity: %v", err)
				}
				pollLifetimeUntil(t, rt, func() bool { s, _ = b.Observe(); return s.Released })
				if s.TargetErr != nil || s.Written != len(data) {
					t.Fatalf("retry: %+v", s)
				}
				if _, err := a.Recover(); err != urex.ErrClosed {
					t.Fatalf("stale recovery after slot reuse = %v, want ErrClosed", err)
				}
				if err := b.Return(); err != nil || b.Return() != urex.ErrClosed {
					t.Fatalf("return: %v", err)
				}
				_ = peer.SetReadDeadline(time.Now().Add(time.Second))
				var buf [64]byte
				for range 2 {
					n, _, err := peer.ReadFromUDP(buf[:])
					if err != nil || !bytes.Equal(buf[:n], data) {
						t.Fatalf("immutable wire packet: %q, %v", buf[:n], err)
					}
				}
			}
			if notified != 4 {
				t.Fatalf("notifications: %d", notified)
			}
		})
	}
}

func TestPacketAttemptCancelKeepsTargetFactsAndSharedHost(t *testing.T) {
	notified := 0
	rt, p, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{Attempts: true, Records: 2,
		OnAttempt: func(urex.PacketAttempt) { notified++ },
	})
	a, err := p.TrySubmit(sealPacket(t, p, peer, []byte("canceled")))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Cancel(); err != nil || a.Cancel() != nil {
		t.Fatalf("cancel: %v", err)
	}
	s, _ := a.Observe()
	if !s.Done || s.Err != urex.ErrClosed || s.Released || notified != 1 {
		t.Fatalf("logical cancellation: %+v notifications=%d", s, notified)
	}
	packet := sealPacket(t, p, peer, []byte("sibling"))
	if _, err := p.TrySubmit(packet); err != urex.ErrWouldBlock {
		t.Fatalf("active target admitted sibling: %v", err)
	}
	pollLifetimeUntil(t, rt, func() bool { s, _ = a.Observe(); return s.Released })
	if s.Err != urex.ErrClosed || s.TargetErr == nil && s.Written != 8 ||
		s.TargetErr != nil && s.TargetErr != zcall.Errno(zcall.ECANCELED) || notified != 2 {
		t.Fatalf("actual target: %+v notifications=%d", s, notified)
	}
	if err := a.Return(); err != nil {
		t.Fatal(err)
	}
	var b urex.PacketAttempt
	pollLifetimeUntil(t, rt, func() bool {
		b, err = p.TrySubmit(packet)
		if err != nil && err != urex.ErrWouldBlock {
			t.Fatal(err)
		}
		return err == nil
	})
	pollLifetimeUntil(t, rt, func() bool { s, _ = b.Observe(); return s.Released })
	if s.Err != nil || s.TargetErr != nil || s.Written != 7 {
		t.Fatalf("sibling target: %+v", s)
	}
	if err := b.Return(); err != nil {
		t.Fatal(err)
	}
}

func TestPacketAttemptOversizeIsOneTerminalResult(t *testing.T) {
	notified := 0
	rt, p, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{Attempts: true, Records: 1, MaxPacket: 65535,
		OnAttempt: func(urex.PacketAttempt) { notified++ },
	})
	a, err := p.TrySubmit(sealPacket(t, p, peer, make([]byte, 65535)))
	if err != nil {
		t.Fatal(err)
	}
	var s urex.PacketAttemptResult
	pollLifetimeUntil(t, rt, func() bool { s, _ = a.Observe(); return s.Released })
	if s.Err != zcall.Errno(zcall.EMSGSIZE) || s.TargetErr != s.Err || s.Written != 0 || notified != 1 {
		t.Fatalf("oversize result: %+v notifications=%d", s, notified)
	}
	for range 10 {
		_ = rt.Poll()
	}
	if notified != 1 {
		t.Fatal("implicit retry")
	}
	if err := a.Return(); err != nil {
		t.Fatal(err)
	}
}

func TestPacketWaitCapacityGenerationAndClose(t *testing.T) {
	wakes := 0
	var observed urex.PacketWait
	var wakeErr error
	rt, p, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{Attempts: true, Records: 1,
		OnWritable: func(w urex.PacketWait, err error) { wakes++; observed, wakeErr = w, err },
	})
	packet := sealPacket(t, p, peer, []byte("held"))
	w, err := p.WaitWritable(urex.PacketWaitStorage)
	if err != nil || wakes != 0 {
		t.Fatal("registration called back inline")
	}
	if _, err := p.WaitWritable(urex.PacketWaitSubmit); err != urex.ErrWouldBlock {
		t.Fatal("duplicate waiter")
	}
	for range 20 {
		_ = rt.Poll()
	}
	if wakes != 0 {
		t.Fatal("busy storage wake")
	}
	if err := w.Cancel(); err != nil || w.Cancel() != urex.ErrClosed {
		t.Fatalf("cancel wait: %v", err)
	}
	v, err := p.WaitWritable(urex.PacketWaitSubmit)
	if err != nil || v == w || w.Cancel() != urex.ErrClosed {
		t.Fatal("stale wait canceled successor")
	}
	pollLifetimeUntil(t, rt, func() bool { return wakes == 1 })
	if observed != v || wakeErr != nil || v.Cancel() != urex.ErrClosed {
		t.Fatal("submission wait required free storage or kept stale generation")
	}
	a, err := p.TrySubmit(packet)
	if err != nil {
		t.Fatal(err)
	}
	w, err = p.WaitWritable(urex.PacketWaitSubmit)
	if err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return wakes == 2 })
	s, _ := a.Observe()
	if !s.Released || observed != w || wakeErr != nil {
		t.Fatal("submission wake preceded target release")
	}
	w, err = p.WaitWritable(urex.PacketWaitStorage)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Return(); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return wakes == 3 })
	if observed != w || wakeErr != nil {
		t.Fatal("lost storage wake without packet input")
	}
	w, _ = p.WaitWritable(urex.PacketWaitSubmit)
	p.Close()
	pollLifetimeUntil(t, rt, p.Retired)
	if observed != w || wakeErr != urex.ErrClosed || wakes != 4 {
		t.Fatalf("close wait: %v wakes=%d", wakeErr, wakes)
	}
}

func TestPacketWaitPollOrder(t *testing.T) {
	var host *urex.Datagrams
	var wait urex.PacketWait
	arm := func() {
		t.Helper()
		var err error
		wait, err = host.WaitWritable(urex.PacketWaitStorage)
		if err != nil {
			t.Fatal(err)
		}
	}
	received := false
	wakes := 0
	rt, p, peer, dest := packetFixture(t, "udp4", urex.DatagramOptions{
		Attempts: true, Records: 1,
		OnPacket: func(urex.PacketView) {
			arm()
			received = true
		},
		OnWritable: func(w urex.PacketWait, err error) {
			if !received || w != wait || err != nil {
				t.Fatalf("received=%v matching wait=%v err=%v", received, w == wait, err)
			}
			wakes++
			if wakes == 1 {
				arm()
			}
		},
	})
	host = p
	if _, err := peer.WriteToUDP([]byte{1}, dest); err != nil {
		t.Fatal(err)
	}

	// Storage is available throughout. Stop at the poll that delivered the packet.
	pollLifetimeUntil(t, rt, func() bool { return received })
	if wakes != 1 {
		t.Fatalf("receive poll delivered %d wakes, want 1", wakes)
	}
	if err := rt.Poll(); err != nil || wakes != 2 {
		t.Fatalf("poll after rearming: wakes=%d err=%v", wakes, err)
	}
}

func TestPacketWaitRequestCapacityWithoutInput(t *testing.T) {
	wakes := 0
	steps := 0
	var p *urex.Datagrams
	var packet urex.Packet
	var attempt urex.PacketAttempt
	driver, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
		if stopping {
			return urex.DriverState{Retired: true}
		}
		steps++
		var err error
		attempt, err = p.TrySubmit(packet)
		if err == urex.ErrWouldBlock {
			if _, err := p.WaitWritable(urex.PacketWaitSubmit); err != nil {
				t.Error(err)
			}
		} else if err != nil {
			t.Error(err)
		}
		return urex.DriverState{}
	}})
	if err != nil {
		t.Fatal(err)
	}
	rt, host, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{Attempts: true, Records: 1,
		OnWritable: func(_ urex.PacketWait, err error) {
			wakes++
			if err != nil {
				t.Error(err)
			}
			if err := driver.Wake(); err != nil {
				t.Error(err)
			}
		},
	}, driver.Middleware())
	p = host
	packet = sealPacket(t, p, peer, nil)
	var held []*uring.ExtSQE
	for {
		x := rt.Ring().ExtSQE()
		if x == nil {
			break
		}
		held = append(held, x)
	}
	defer func() {
		for _, x := range held {
			rt.Ring().PutExtSQE(x)
		}
	}()
	for range 10 {
		_ = rt.Poll()
	}
	if wakes != 0 || steps != 1 {
		t.Fatalf("blocked producer kept running: wakes=%d steps=%d", wakes, steps)
	}
	// One ordinary context admits the attempt while the receive stays armed.
	i := len(held) - 1
	rt.Ring().PutExtSQE(held[i])
	held = held[:i]
	pollLifetimeUntil(t, rt, func() bool { return wakes == 1 })
	if steps != 2 {
		t.Fatalf("producer did not resume: steps=%d", steps)
	}
	pollLifetimeUntil(t, rt, func() bool { s, _ := attempt.Observe(); return s.Released })
	if err := attempt.Return(); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		_ = rt.Poll()
	}
	if wakes != 1 || steps != 2 {
		t.Fatal("capacity wake repeated")
	}
}

func TestPacketAttemptCloseRetainsCallerLoan(t *testing.T) {
	rt, p, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{Attempts: true, Records: 1})
	a, err := p.TrySubmit(sealPacket(t, p, peer, []byte("close")))
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	var s urex.PacketAttemptResult
	pollLifetimeUntil(t, rt, func() bool { s, _ = a.Observe(); return s.Released })
	if !s.Done || s.Err != urex.ErrClosed || p.Retired() {
		t.Fatalf("closure: %+v", s)
	}
	packet, err := a.Recover()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.TrySubmit(packet); err != urex.ErrClosed {
		t.Fatalf("closed host admission: %v", err)
	}
	if err := packet.Return(); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, p.Retired)
}

func TestPacketWaitSQCapacityWithoutInput(t *testing.T) {
	wakes := 0
	rt, p, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{Attempts: true, Records: 1,
		OnWritable: func(_ urex.PacketWait, err error) {
			wakes++
			if err != nil {
				t.Error(err)
			}
		},
	})
	packet := sealPacket(t, p, peer, []byte("SQ retry"))
	// Direct no-ops fill only the SQ, leaving completion contexts available.
	for range uring.EntriesPico {
		if err := rt.Ring().Nop(uring.ForFD(0)); err != nil {
			t.Fatal(err)
		}
	}
	if rt.Ring().SQAvailable() != 0 {
		t.Fatal("SQ was not filled")
	}
	if _, err := p.TrySubmit(packet); err != urex.ErrWouldBlock {
		t.Fatalf("SQ pressure: %v", err)
	}
	if _, err := p.WaitWritable(urex.PacketWaitSubmit); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return wakes == 1 })
	a, err := p.TrySubmit(packet)
	if err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { s, _ := a.Observe(); return s.Released })
	if err := a.Return(); err != nil {
		t.Fatal(err)
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	var data [32]byte
	n, _, err := peer.ReadFromUDP(data[:])
	if err != nil || string(data[:n]) != "SQ retry" {
		t.Fatalf("rejected packet lost: %q %v", data[:n], err)
	}
}

func TestPacketAttemptRejectsInvalidCapabilitiesAndModes(t *testing.T) {
	if _, ok := (urex.PacketAttempt{}).Observe(); ok {
		t.Fatal("zero observation")
	}
	if (urex.PacketAttempt{}).Cancel() != urex.ErrClosed || (urex.PacketAttempt{}).Return() != urex.ErrClosed || (urex.PacketWait{}).Cancel() != urex.ErrClosed {
		t.Fatal("zero capability accepted")
	}
	for _, o := range []urex.DatagramOptions{
		{Attempts: true, OnReceipt: func(urex.PacketReceipt) {}},
		{OnAttempt: func(urex.PacketAttempt) {}},
		{OnWritable: func(urex.PacketWait, error) {}},
	} {
		if _, err := urex.NewDatagrams(o); err != urex.ErrInvalidParam {
			t.Fatal("mixed callbacks accepted")
		}
	}
	_, p, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{Records: 1})
	packet := sealPacket(t, p, peer, nil)
	if _, err := p.TrySubmit(packet); err != urex.ErrInvalidParam {
		t.Fatal("queued host accepted attempt")
	}
	if err := packet.Return(); err != nil {
		t.Fatal(err)
	}
}
