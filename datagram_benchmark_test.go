// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"net"
	"testing"
	"unsafe"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

type packetWireHarness struct {
	rt       *Runtime
	host     *Datagrams
	peer     *sock.NetSocket
	out, in  packetBuffer
	pending  Packet
	finished int
	err      error
}

// Arm one wait per offer. The owner checks capacity after this callback,
// whether the packet stayed with the producer or moved to a live target.
func (h *packetWireHarness) submit(r Packet) {
	w, err := h.host.WaitWritable(PacketWaitSubmit)
	if err == nil {
		_, err = h.host.TrySubmit(r)
		switch err {
		case nil:
			return
		case ErrWouldBlock:
			h.pending = r
			return
		}
		_ = w.Cancel()
	}
	_ = r.Return()
	h.err = err
}

func (h *packetWireHarness) writable(_ PacketWait, err error) {
	if err != nil {
		h.err = err
	}
	if h.pending == (Packet{}) {
		return
	}
	r := h.pending
	h.pending = Packet{}
	if h.err != nil {
		_ = r.Return()
		return
	}
	h.submit(r)
}

func (h *packetWireHarness) attempt(a PacketAttempt) {
	result, ok := a.Observe()
	if !ok {
		h.err = ErrClosed
		return
	}
	if !result.Released {
		return
	}
	r, err := a.Recover()
	if err != nil {
		_ = a.Return()
		h.err = err
		return
	}
	// Only retry a whole unsent datagram on the offer's existing wait.
	if result.Written == 0 && (result.Err == ErrWouldBlock || result.Err == zcall.Errno(zcall.EINTR)) {
		h.pending = r
		return
	}
	if err := r.Return(); err != nil {
		h.err = err
	} else if result.Err != nil {
		h.err = result.Err
	} else {
		h.finished++
	}
}

func newPacketWireHarness(t testing.TB, attempts bool) *packetWireHarness {
	t.Helper()
	h := new(packetWireHarness)
	var p *Datagrams
	o := DatagramOptions{Receives: 2, Records: 2, MaxPacket: 32, Attempts: attempts,
		OnPacket: func(v PacketView) {
			d, err := p.Borrow(len(v.Bytes()))
			if err != nil {
				h.err = err
				return
			}
			copy(d.Bytes(), v.Bytes())
			r, err := d.Commit(len(v.Bytes()), v.Info().DatagramPath)
			if err != nil {
				_ = d.Abort()
				h.err = err
				return
			}
			if attempts {
				h.submit(r)
			} else {
				_, h.err = p.TrySend(r)
			}
		},
		OnError: func(err error) { h.err = err },
	}
	if attempts {
		o.OnWritable = h.writable
		o.OnAttempt = h.attempt
	} else {
		o.OnReceipt = func(r PacketReceipt) {
			result, _ := r.Observe()
			if result.Err != nil {
				h.err = result.Err
				return
			}
			h.err = r.Return()
			h.finished++
		}
	}
	p, h.err = NewDatagrams(o)
	h.host = p
	if h.err != nil {
		t.Fatal(h.err)
	}
	ro := DefaultRuntimeOptions()
	ro.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	h.rt, h.err = NewRuntime(p.Middleware()(NoopHandler{}), ro)
	if h.err != nil {
		t.Fatal(h.err)
	}
	t.Cleanup(func() {
		if err := h.rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	local, err := sock.ListenUDP4(&sock.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.BindFD(int32(local.FD().Raw())); err != nil {
		_ = local.Close()
		t.Fatal(err)
	}
	// Bind without reuse so the peer cannot share the host's echo port.
	h.peer, err = sock.NewNetUDPSocket(false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.peer.Close() })
	if err := h.peer.Bind(sock.NewSockaddrInet4([4]byte{127, 0, 0, 1}, 0)); err != nil {
		t.Fatal(err)
	}
	h.out.data, h.in.data = make([]byte, 32), make([]byte, 32)
	copy(h.out.data, "packet payload")
	h.out.send(32, DatagramPath{Peer: p.LocalAddr()})
	if err := h.rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *packetWireHarness) cycle() {
	goal := h.finished + 1
	if n, errno := zcall.Sendmsg(uintptr(h.peer.FD().Raw()), unsafe.Pointer(&h.out.msg), zcall.MSG_DONTWAIT); errno != 0 || n != 32 {
		panic("packet peer send")
	}
	received := false
	for !received || h.finished != goal || h.host.waitKind != 0 {
		if err := h.rt.Poll(); err != nil && err != ErrWouldBlock {
			panic(err)
		}
		if h.err != nil {
			panic(h.err)
		}
		if !received {
			h.in.receive()
			n, errno := zcall.Recvmsg(uintptr(h.peer.FD().Raw()), unsafe.Pointer(&h.in.msg), zcall.MSG_DONTWAIT)
			if errno == 0 {
				if n != 32 {
					panic("packet peer length")
				}
				received = true
			} else if errno != uintptr(zcall.EAGAIN) {
				panic(zcall.Errno(errno))
			}
		}
	}
}

func TestDatagramsFreshIOAllocations(t *testing.T) {
	h := newPacketWireHarness(t, false)
	if n := FirstUseAllocs(h.cycle); n != 0 {
		t.Fatalf("fresh packet I/O allocations: %v", n)
	}
	if n := testing.AllocsPerRun(100, h.cycle); n != 0 {
		t.Fatalf("reused packet I/O allocations: %v", n)
	}
}

func BenchmarkNativeDatagramRoundTrip32(b *testing.B) {
	h := newPacketWireHarness(b, false)
	b.ReportAllocs()
	b.SetBytes(32)
	b.ResetTimer()
	for range b.N {
		h.cycle()
	}
}

func TestPacketAttemptsFreshIOAllocations(t *testing.T) {
	h := newPacketWireHarness(t, true)
	if n := FirstUseAllocs(h.cycle); n != 0 {
		t.Fatalf("fresh attempt I/O allocations: %v", n)
	}
	if n := testing.AllocsPerRun(100, h.cycle); n != 0 {
		t.Fatalf("reused attempt I/O allocations: %v", n)
	}
}

func TestPacketCancelFreshIOAllocations(t *testing.T) {
	h := newPacketWireHarness(t, true)
	h.host.options.OnPacket = nil
	h.host.options.OnAttempt = func(a PacketAttempt) {
		r, _ := a.Observe()
		if !r.Done || r.Err != ErrClosed {
			panic("logical cancellation")
		}
		if !r.Released {
			return
		}
		if r.TargetErr != nil && r.TargetErr != zcall.Errno(zcall.ECANCELED) || r.TargetErr == nil && r.Written != 32 {
			panic("canceled target result")
		}
		h.err = a.Return()
		h.finished++
	}
	path := DatagramPath{Peer: h.host.LocalAddr()}
	cycle := func() {
		goal := h.finished + 1
		d, err := h.host.Borrow(32)
		if err != nil {
			panic(err)
		}
		p, err := d.Commit(32, path)
		if err != nil {
			panic(err)
		}
		a, err := h.host.TrySubmit(p)
		if err != nil {
			panic(err)
		}
		if err := a.Cancel(); err != nil {
			panic(err)
		}
		for h.finished != goal || h.host.txCancel != 0 {
			if err := h.rt.Poll(); err != nil && err != ErrWouldBlock {
				panic(err)
			}
			if h.err != nil {
				panic(h.err)
			}
		}
	}
	if n := FirstUseAllocs(cycle); n != 0 {
		t.Fatalf("fresh cancellation I/O allocations: %v", n)
	}
	if n := testing.AllocsPerRun(100, cycle); n != 0 {
		t.Fatalf("reused cancellation I/O allocations: %v", n)
	}
}

func BenchmarkNativePacketAttemptRoundTrip32(b *testing.B) {
	h := newPacketWireHarness(b, true)
	b.ReportAllocs()
	b.SetBytes(32)
	b.ResetTimer()
	for range b.N {
		h.cycle()
	}
}
