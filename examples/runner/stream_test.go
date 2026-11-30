// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package main

import (
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func testAccept(t *testing.T, n int) (*acceptOwner, *sock.TCPListener) {
	t.Helper()
	listener, err := sock.ListenTCP4(&sock.TCPAddr{IP: []byte{127, 0, 0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	r, err := newRing()
	if err != nil {
		t.Fatal(err)
	}
	o, err := newAcceptOwner(r, n)
	if err != nil {
		r.Stop()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		o.stop()
		deadline := time.Now().Add(3 * time.Second)
		var bo iox.Backoff
		for !o.settled() && time.Now().Before(deadline) {
			if err := o.service(); err != nil {
				t.Error(err)
				return
			}
			bo.Wait()
		}
		if !o.settled() {
			t.Error("accept owner still holds native custody")
			return
		}
		if err := o.release(); err != nil {
			t.Error(err)
			return
		}
		if err := r.Stop(); err != nil {
			t.Error(err)
		}
	})
	return o, listener
}
func connect(t *testing.T, l *sock.TCPListener) *sock.TCPConn {
	t.Helper()
	d := sock.TCPDialer{Timeout: time.Second}
	c, err := d.Dial4(nil, l.Addr().(*sock.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
func acceptEvent(t *testing.T, l *takt.SubscriptionLoop[*acceptOwner, int32]) takt.StreamEvent[int32] {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var bo iox.Backoff
	for time.Now().Before(deadline) {
		events, err := l.Poll()
		if err != nil {
			t.Fatal(err)
		}
		if len(events) > 0 {
			return events[0]
		}
		bo.Wait()
	}
	t.Fatal("accept timeout")
	return takt.StreamEvent[int32]{}
}
func TestNativeStreamUnclaimedAndLateDisposal(t *testing.T) {
	o, listener := testAccept(t, 2)
	l := takt.NewSubscriptionLoop[*acceptOwner, int32](o, 1, takt.WithMaxStreamCompletions(2))
	if _, err := l.Subscribe(acceptOp{int32(listener.FD().Fd())}); err != nil {
		t.Fatal(err)
	}
	connect(t, listener)
	first := acceptEvent(t, l)
	if !first.HasValue || first.Final {
		t.Fatal(first)
	}
	connect(t, listener)
	// Fetch an event into the native owner without delivering it to the loop.
	deadline := time.Now().Add(3 * time.Second)
	var bo iox.Backoff
	for len(o.events) == 0 && time.Now().Before(deadline) {
		if err := o.service(); err != nil {
			t.Fatal(err)
		}
		bo.Wait()
	}
	if len(o.events) == 0 {
		t.Fatal("missing buffered accept")
	}
	o.stop()
	l.Drain()
	if o.closed != 2 {
		t.Fatalf("unclaimed/buffered descriptors closed=%d want 2", o.closed)
	}
	for !o.settled() && time.Now().Before(deadline) {
		if err := o.service(); err != nil {
			t.Fatal(err)
		}
		bo.Wait()
	}
	if !o.settled() {
		t.Fatal("route retirement incomplete")
	}
	if o.take(first.Value) {
		t.Fatal("abandoned descriptor still claimable")
	}
}
func TestNativeStreamClaimSurvivesRouteRetirement(t *testing.T) {
	o, listener := testAccept(t, 1)
	l := takt.NewSubscriptionLoop[*acceptOwner, int32](o, 1, takt.WithMaxStreamCompletions(1))
	sub, err := l.Subscribe(acceptOp{int32(listener.FD().Fd())})
	if err != nil {
		t.Fatal(err)
	}
	client := connect(t, listener)
	e := acceptEvent(t, l)
	if !e.HasValue || !o.take(e.Value) {
		t.Fatal("claim failed")
	}
	defer zcall.Close(uintptr(e.Value))
	if err = l.Cancel(sub); err != nil {
		t.Fatal(err)
	}
	final := acceptEvent(t, l)
	if !final.Final {
		t.Fatal("expected terminal route")
	}
	if o.closed != 0 {
		t.Fatal("route retirement closed application descriptor")
	}
	if _, err = client.Write([]byte{7}); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	deadline := time.Now().Add(time.Second)
	var bo iox.Backoff
	for time.Now().Before(deadline) {
		n, errno := zcall.Read(uintptr(e.Value), b[:])
		if errno == uintptr(zcall.EAGAIN) {
			bo.Wait()
			continue
		}
		if errno != 0 || n != 1 || b[0] != 7 {
			t.Fatalf("claimed fd: n=%d errno=%d byte=%d", n, errno, b[0])
		}
		l.Drain()
		return
	}
	t.Fatal("claimed descriptor stopped working")
}

func TestNativeStreamSuccessfulReplyAfterAbandonment(t *testing.T) {
	o, listener := testAccept(t, 1)
	l := takt.NewSubscriptionLoop[*acceptOwner, int32](o, 1, takt.WithMaxStreamCompletions(1))
	if _, err := l.Subscribe(acceptOp{int32(listener.FD().Fd())}); err != nil {
		t.Fatal(err)
	}
	connect(t, listener)
	var fetched [1]uring.ExtCQE
	deadline := time.Now().Add(3 * time.Second)
	var bo iox.Backoff
	n := 0
	for n == 0 && time.Now().Before(deadline) {
		var err error
		n, err = o.ring.WaitExtended(fetched[:])
		if err != nil && !iox.IsWouldBlock(err) {
			t.Fatal(err)
		}
		if n == 0 {
			bo.Wait()
		}
	}
	if n != 1 || fetched[0].Res < 0 {
		t.Fatal("missing successful native accept")
	}
	o.stop()
	l.Drain()
	o.observe(fetched[0])
	if o.closed != 1 {
		t.Fatal("late successful accept was not disposed")
	}
	if errno := zcall.Close(uintptr(fetched[0].Res)); errno != uintptr(zcall.EBADF) {
		t.Fatalf("late descriptor remains open: errno=%d", errno)
	}
}

func TestNativeStreamBoundedAcquisitionOverflow(t *testing.T) {
	o, listener := testAccept(t, 1)
	l := takt.NewSubscriptionLoop[*acceptOwner, int32](o, 1, takt.WithMaxStreamCompletions(1))
	if _, err := l.Subscribe(acceptOp{int32(listener.FD().Fd())}); err != nil {
		t.Fatal(err)
	}
	connect(t, listener)
	first := acceptEvent(t, l)
	if !first.HasValue {
		t.Fatal(first)
	}
	connect(t, listener)
	overflow := acceptEvent(t, l)
	if overflow.HasValue || overflow.Final || overflow.EventErr != errAcceptCapacity || o.closed != 1 {
		t.Fatal("overflow lost acquisition accounting", overflow)
	}
	o.stop()
	l.Drain()
	if o.closed != 2 {
		t.Fatal("unclaimed first descriptor leaked")
	}
}
