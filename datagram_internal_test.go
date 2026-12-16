// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func packetState(t *testing.T) *Datagrams {
	t.Helper()
	p, err := NewDatagrams(DatagramOptions{Receives: 1, Records: 2, MaxPacket: 64})
	if err != nil {
		t.Fatal(err)
	}
	bindRuntimeGraph(p, &Runtime{})
	p.bound, p.ipv4, p.local = true, true, netip.MustParseAddrPort("127.0.0.1:9000")
	return p
}

func packetRecordForTest(t *testing.T, p *Datagrams, n int) PacketReceipt {
	t.Helper()
	d, err := p.Borrow(n)
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.Commit(n, DatagramPath{Peer: netip.MustParseAddrPort("127.0.0.1:9001")})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := p.TrySend(r)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestDatagramCompletionResiduals(t *testing.T) {
	for _, result := range []int32{0, 2, -int32(zcall.EMSGSIZE)} {
		p := packetState(t)
		receipt := packetRecordForTest(t, p, 4)
		p.txToken = 11
		p.complete(packetSend, &uring.ExtCQE{Res: -int32(zcall.EAGAIN)})
		if s, _ := receipt.Observe(); s.Done || s.Released || p.txToken != 0 || !p.txPoll {
			t.Fatal("EAGAIN consumed packet")
		}
		if err := receipt.Return(); err != ErrWouldBlock {
			t.Fatalf("early return: %v", err)
		}
		p.txToken = 12
		p.complete(packetWriteReady, &uring.ExtCQE{})
		if p.txToken != 0 || p.txPoll || p.head < 0 {
			t.Fatal("readiness consumed packet")
		}
		p.txToken = 13
		p.complete(packetSend, &uring.ExtCQE{Res: result})
		s, ok := receipt.Observe()
		if !ok || !s.Done || !s.Released || s.Written != max(0, int(result)) || p.head != -1 {
			t.Fatalf("result: %+v", s)
		}
		if result >= 0 && s.Err != io.ErrShortWrite {
			t.Fatalf("short datagram: %v", s.Err)
		}
		if result < 0 && s.Err != zcall.Errno(zcall.EMSGSIZE) {
			t.Fatalf("failure: %v", s.Err)
		}
		if err := receipt.Return(); err != nil {
			t.Fatal(err)
		}
		if _, ok := receipt.Observe(); ok {
			t.Fatal("stale receipt")
		}
	}
}

func TestQueuedPacketWriteReadiness(t *testing.T) {
	h := newPacketWireHarness(t, false)
	// Service the next FIFO head from the state reached after a send CQE reports EAGAIN.
	h.host.txPoll = true
	h.cycle()
	if h.host.txPoll || h.host.txToken != 0 {
		t.Fatal("transmit target still live after the peer received the packet")
	}
}

func TestDatagramReadReadinessUsesReceiveContext(t *testing.T) {
	h := newPacketWireHarness(t, false)
	p := h.host
	p.rxPoll = true // State after a receive returns EAGAIN.
	if !h.rt.pumpDatagrams() || p.rxToken == 0 || p.rxToken != loadToken(&p.rxSQE) {
		t.Fatal("readability wait did not use the host receive context")
	}
	h.cycle()
	h.rt.pumpDatagrams()
	if p.rxPoll || p.rxSlot < 0 || p.rxToken != loadToken(&p.rxSQE) {
		t.Fatal("receive did not rearm on the same context after readability")
	}
}

func TestDatagramRetryPreservesLastInputGeneration(t *testing.T) {
	h := newPacketWireHarness(t, false)
	p := h.host
	const last = ^uint64(0)
	for i := range p.inputs {
		p.inputs[i].generation = last - 1
	}
	echo := p.options.OnPacket
	p.options.OnPacket = func(v PacketView) {
		if v.generation != last {
			t.Errorf("delivered generation %d, want %d", v.generation, last)
		}
		echo(v)
	}
	h.cycle() // Deliver the first slot's final view.
	pollNativeUntil(t, h.rt, func() bool { return p.rxSlot >= 0 })
	// Reap a real receive failure before allowing the runtime to rearm.
	cancel, err := p.cancel(p.rxToken, packetCancelRead)
	if err != nil {
		t.Fatal(err)
	}
	p.rxCancel = cancel
	pair := collectControlCQEs(t, h.rt.backend, 2)
	target, control := pair[p.rxToken], pair[cancel]
	if target.Res != -int32(zcall.ECANCELED) || control.Res != 0 {
		t.Fatalf("receive %d, cancel %d", target.Res, control.Res)
	}
	h.rt.handleExtCQE(t.Context(), &target)
	h.rt.handleExtCQE(t.Context(), &control)
	if h.err != zcall.Errno(zcall.ECANCELED) {
		t.Fatalf("host error = %v", h.err)
	}
	h.err = nil

	if err := p.receive(); err != nil {
		t.Fatalf("canceled receive consumed the last available view: %v", err)
	}
	h.cycle()
	if p.rxToken != 0 || p.receive() != ErrWouldBlock {
		t.Fatal("a receive was admitted after both final views")
	}
}

func TestDatagramOutputGenerationExhaustion(t *testing.T) {
	p := packetState(t)
	p.options.Attempts = true
	const last = ^uint64(0)
	for i := range p.records {
		p.records[i].generation = last - 1
	}
	first, err := p.Borrow(1)
	if err != nil || first.generation != last || first.Abort() != nil {
		t.Fatal("could not issue and return the first record's final draft")
	}
	var notified PacketWait
	var second PacketDraft
	p.options.OnWritable = func(w PacketWait, wakeErr error) {
		notified = w
		if wakeErr != nil {
			t.Fatal(wakeErr)
		}
		second, err = p.Borrow(1)
		if err != nil {
			t.Fatalf("storage-ready callback could not borrow the free sibling: %v", err)
		}
	}
	w, err := p.WaitWritable(PacketWaitStorage)
	if err != nil || !p.pumpAttempts() || notified != w || second.slot == first.slot || second.generation != last {
		t.Fatal("storage wait did not select the remaining record")
	}
	w, err = p.WaitWritable(PacketWaitStorage)
	if err != nil || second.Abort() != nil {
		t.Fatal("could not wait across the final return")
	}
	if p.pumpAttempts() || notified == w {
		t.Fatal("exhausted storage woke a parked producer")
	}
	if _, err := p.Borrow(1); err != ErrWouldBlock || first.Abort() != ErrClosed || second.Abort() != ErrClosed {
		t.Fatal("exhausted record or stale draft became usable")
	}
	if err := w.Cancel(); err != nil {
		t.Fatal(err)
	}
	p.Close()
	if !p.Retired() {
		t.Fatal("final draft return kept the host live")
	}
}

func bindDatagramLoopback(t *testing.T, p *Datagrams) {
	t.Helper()
	s, err := sock.ListenUDP4(&sock.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.BindFD(int32(s.FD().Raw())); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
}

func TestDatagramRetirementOrder(t *testing.T) {
	mux := new(ServeMux)
	var hosts [5]*Datagrams
	var rt *Runtime
	var wakes int
	for i := range hosts {
		p, err := NewDatagrams(DatagramOptions{
			Receives: 1, Records: 1, MaxPacket: 8, Attempts: true,
			OnWritable: func(_ PacketWait, err error) {
				wakes++
				// Hosts 0 and 4 have retired. Host 2 still owns its socket.
				if n := rt.snapshotWorld().ServiceObligations; err != ErrClosed || n != 3 {
					t.Errorf("closing wake: %v, live hosts: %d", err, n)
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		mux.Handle(p.Middleware()(NoopHandler{}))
		hosts[i] = p
	}
	rt = newInternalTestRuntime(t, mux)
	bindDatagramLoopback(t, hosts[2])
	if _, err := hosts[2].WaitWritable(PacketWaitStorage); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 2, 4} {
		hosts[i].Close()
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := rt.Poll(); err != nil {
		t.Fatal(err)
	}
	want := []*Datagrams{hosts[1], hosts[3]}
	if wakes != 1 || !slices.Equal(rt.datagrams, want) {
		t.Fatalf("wakes %d, hosts %v, want %v", wakes, rt.datagrams, want)
	}
	mux.Handle(hosts[2].Middleware()(NoopHandler{}))
	if hosts[2].runtime != rt || !slices.Equal(rt.datagrams, want) {
		t.Fatal("late registration changed a retired host's binding or schedule")
	}
}

func TestDatagramRetirementPreservesReceiveProgress(t *testing.T) {
	mux := new(ServeMux)
	var hosts [2]*Datagrams
	for i := range hosts {
		p, err := NewDatagrams(DatagramOptions{Receives: 1, Records: 1, MaxPacket: 8})
		if err != nil {
			t.Fatal(err)
		}
		mux.Handle(p.Middleware()(NoopHandler{}))
		hosts[i] = p
	}
	rt := newInternalTestRuntime(t, mux)
	first, live := hosts[0], hosts[1]
	bindDatagramLoopback(t, live)
	first.Close()
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The first host has no socket to close. Only posting the receive advances this poll.
	if err := rt.Poll(); err != nil {
		t.Fatalf("first receive: %v", err)
	}
	if !first.Retired() || len(rt.datagrams) != 1 || rt.datagrams[0] != live || live.rxToken == 0 {
		t.Fatalf("retired %v, hosts %v, receive token %d", first.Retired(), rt.datagrams, live.rxToken)
	}
	if err := rt.Poll(); err != ErrWouldBlock {
		t.Fatalf("poll with receive pending: got %v, want ErrWouldBlock", err)
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestDatagramRetirementAfterReturn(t *testing.T) {
	h := newPacketWireHarness(t, false)
	d, err := h.host.Borrow(1)
	if err != nil {
		t.Fatal(err)
	}
	h.host.Close()
	if err := h.rt.Poll(); err != nil {
		t.Fatal(err)
	}
	if h.host.fd >= 0 || len(h.rt.datagrams) != 1 || !h.rt.hasDrainWork() || h.rt.shutdownReady() {
		t.Fatal("socket close lost the outstanding draft")
	}
	if err := d.Abort(); err != nil {
		t.Fatal(err)
	}
	if h.rt.hasDrainWork() || !h.rt.shutdownReady() {
		t.Fatal("last return should settle the host before the next poll")
	}
	var progress bool
	if n := FirstUseAllocs(func() { progress = h.rt.pumpDatagrams() }); n != 0 || progress || len(h.rt.datagrams) != 0 {
		t.Fatalf("retirement: %v allocations, progress %v, hosts %v", n, progress, h.rt.datagrams)
	}
}

func TestDatagramCloseSettlesReceiveAndCancel(t *testing.T) {
	for _, target := range []uint8{packetReceive, packetReadReady} {
		for _, cancelFirst := range []bool{false, true} {
			p := packetState(t)
			p.runtime.packetRoutes = newBoundedTokenRouteTable[packetRoute](4)
			p.rxToken = loadToken(&p.rxSQE)
			if target == packetReceive {
				p.rxSlot, p.freeInput = 0, p.inputs[0].next
			}
			cancel := &p.runtime.cancelSQE
			p.rxCancel = tokenFromContext(uring.PackExtended(cancel))
			storeToken(cancel, p.rxCancel)
			p.remember(p.rxToken, target)
			p.remember(p.rxCancel, packetCancelRead)
			p.Close()

			first := uring.ExtCQE{Ext: &p.rxSQE, Res: -int32(zcall.ECANCELED)}
			last := uring.ExtCQE{Ext: cancel}
			if cancelFirst {
				first, last = last, first
			}
			p.runtime.handleExtCQE(t.Context(), &first)
			if p.Retired() {
				t.Fatalf("target %d, cancel first %v: retired with one completion pending", target, cancelFirst)
			}
			p.runtime.handleExtCQE(t.Context(), &last)
			if !p.Retired() || p.runtime.packetRoutes.Len() != 0 {
				t.Fatalf("target %d, cancel first %v: failed to retire", target, cancelFirst)
			}
		}
	}
}

func TestDatagramStopKeepsLateProgressAndIdentity(t *testing.T) {
	for _, order := range []string{"target-first", "cancel-first"} {
		t.Run(order, func(t *testing.T) {
			p := packetState(t)
			receipt := packetRecordForTest(t, p, 4)
			p.runtime.packetRoutes = newBoundedTokenRouteTable[packetRoute](4)
			cancel := &p.runtime.cancelSQE
			p.txToken = loadToken(p.queuedTX)
			p.txCancel = tokenFromContext(uring.PackExtended(cancel))
			storeToken(cancel, p.txCancel)
			p.remember(p.txToken, packetSend)
			p.remember(p.txCancel, packetCancelWrite)
			p.txCancelRequested = true
			p.Close()
			p.drain()
			targetCQE := uring.ExtCQE{Ext: p.queuedTX, Res: 4}
			cancelCQE := uring.ExtCQE{Ext: cancel, Res: -int32(zcall.ENOENT)}
			settle := func(cqe *uring.ExtCQE) {
				p.runtime.handleExtCQE(t.Context(), cqe)
			}
			if order == "cancel-first" {
				settle(&cancelCQE)
				if s, _ := receipt.Observe(); s.Released || p.Retired() {
					t.Fatal("cancel released the outstanding target")
				}
			}
			settle(&targetCQE)
			s, ok := receipt.Observe()
			if !ok || !s.Done || s.Err != ErrClosed || !s.Released || s.Written != 4 || s.ObservedAt.IsZero() {
				t.Fatalf("late result: %+v", s)
			}
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
			if order == "target-first" {
				if p.Retired() {
					t.Fatal("pending cancellation lost")
				}
				settle(&cancelCQE)
			}
			if !p.Retired() {
				t.Fatal("settled host retained")
			}
		})
	}
}

func TestDatagramInputLoanMetadataAndGeneration(t *testing.T) {
	p := packetState(t)
	b := &p.inputs[0]
	p.freeInput = b.next
	b.generation, b.delivering, b.length = 5, true, 3
	copy(b.buffer.data, "abc")
	v := PacketView{p, 0, 5}
	loan, err := v.Retain()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Retain(); err != ErrWouldBlock {
		t.Fatal("duplicate retain")
	}
	p.Close()
	if p.Retired() {
		t.Fatal("input loan lost")
	}
	if got, ok := loan.View(); !ok || string(got.Bytes()) != "abc" {
		t.Fatal("lost loan")
	}
	if err := loan.Return(); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Retain(); err != ErrWouldBlock {
		t.Fatal("second loan aliases first")
	}
	b.delivering = false
	if _, err := v.Retain(); err != ErrClosed {
		t.Fatal("borrow escaped callback")
	}
	b.generation++
	if err := loan.Return(); err != ErrClosed {
		t.Fatal("stale return")
	}
	if !p.Retired() {
		t.Fatal("returned loan retained")
	}
}

func TestDatagramStorageAndMetadataAllocateNothing(t *testing.T) {
	p := packetState(t)
	path := DatagramPath{Peer: netip.MustParseAddrPort("127.0.0.1:9001"), Local: netip.MustParseAddr("127.0.0.1"), Interface: 1, ECN: 2}
	if got := testing.AllocsPerRun(100, func() {
		d, err := p.Borrow(8)
		if err != nil {
			panic(err)
		}
		r, err := d.Commit(8, path)
		if err != nil {
			panic(err)
		}
		b := &p.records[d.slot].buffer
		b.send(8, path)
		_ = p.metadata(b, time.Time{})
		if err := r.Return(); err != nil {
			panic(err)
		}
	}); got != 0 {
		t.Fatalf("allocations: %v", got)
	}
}

func TestDatagramMetadataFlagsAndBounds(t *testing.T) {
	p := packetState(t)
	var b packetBuffer
	b.msg.Flags = zcall.MSG_TRUNC | zcall.MSG_CTRUNC
	b.msg.Controllen = uint64(len(b.control)) + 20
	// An invalid cmsg length must not reinterpret residual bytes or panic.
	for _, length := range []uint64{0, 15, 500} {
		binary.NativeEndian.PutUint64(b.control[:], length)
		info := p.metadata(&b, time.Time{})
		if !info.Truncated || !info.ControlTruncated || info.ECNKnown {
			t.Fatalf("metadata: %+v", info)
		}
	}
}

func TestDatagramsAcceptProvisionedBinding(t *testing.T) {
	p, err := NewDatagrams(DatagramOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateRuntimeGraph(p.Middleware()(NoopHandler{})); err != nil {
		t.Fatal(err)
	}
}

func TestDatagramWirePathAndAbsentControl(t *testing.T) {
	p := packetState(t)
	p.ipv6 = true
	peer := netip.MustParseAddrPort("[::ffff:127.0.0.1]:80")
	for _, invalid := range []string{"[::ffff:0.0.0.0]:80", "[::ffff:127.0.0.1%lo]:80"} {
		if p.validPath(DatagramPath{Peer: netip.MustParseAddrPort(invalid)}) {
			t.Fatalf("accepted peer %s", invalid)
		}
	}
	for _, c := range []struct {
		local string
		ok    bool
	}{{"127.0.0.1", true}, {"::ffff:127.0.0.1", true}, {"::1", false}, {"fe80::1%lo", false}} {
		path := DatagramPath{Peer: peer, Local: netip.MustParseAddr(c.local)}
		if got := p.validPath(path); got != c.ok {
			t.Fatalf("path %+v: %v", path, got)
		}
	}
	for _, tc := range []struct{ bind, want string }{
		{"0.0.0.0", ""}, {"::", ""}, {"::ffff:0.0.0.0", ""},
		{"127.0.0.1", "127.0.0.1"}, {"::ffff:127.0.0.1", "::ffff:127.0.0.1"},
		{"fe80::1%3", "fe80::1"},
	} {
		p.local = netip.AddrPortFrom(netip.MustParseAddr(tc.bind), 9000)
		var want netip.Addr
		if tc.want != "" {
			want = netip.MustParseAddr(tc.want)
		}
		for _, flags := range []int32{0, zcall.MSG_CTRUNC} {
			var b packetBuffer
			b.msg.Flags = flags
			info := p.metadata(&b, time.Time{})
			if info.LocalKnown != want.IsValid() || info.Local != want || info.ECNKnown || info.ControlTruncated != (flags != 0) {
				t.Errorf("bind %s, flags %d: %+v", tc.bind, flags, info)
			}
		}
	}
}

func TestDatagramDestinationWithTruncatedControl(t *testing.T) {
	p := packetState(t)
	p.local = netip.MustParseAddrPort("[::ffff:0.0.0.0]:9000")
	var b packetBuffer
	b.msg.Flags = zcall.MSG_CTRUNC
	for _, ip := range [][4]byte{{127, 0, 0, 1}, {127, 0, 0, 2}} {
		data := b.cmsg(0, zcall.IPPROTO_IP, packetIPInfo, 12)
		copy(data[8:], ip[:])
		b.msg.Controllen = 28
		got := p.metadata(&b, time.Time{})
		if !got.ControlTruncated || !got.LocalKnown || got.Local != netip.AddrFrom4(ip) {
			t.Fatalf("complete packet info for %v: %+v", ip, got)
		}
		b.msg.Controllen--
		got = p.metadata(&b, time.Time{})
		if !got.ControlTruncated || got.LocalKnown || got.Local.IsValid() {
			t.Fatalf("incomplete packet info for %v: %+v", ip, got)
		}
	}
}

func TestDatagramScopedPeerWithoutControl(t *testing.T) {
	p := packetState(t)
	p.local = netip.MustParseAddrPort("[fe80::1%3]:9000")
	peer := netip.MustParseAddrPort("[fe80::2]:8000")
	var b packetBuffer
	b.send(0, DatagramPath{Peer: peer, Interface: 3})
	b.msg.Controllen = 0
	info := p.metadata(&b, time.Time{})
	if info.Peer != peer || info.Interface != 3 || !info.LocalKnown || info.Local != netip.MustParseAddr("fe80::1") {
		t.Fatal(info)
	}
}
