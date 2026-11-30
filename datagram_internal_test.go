// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"encoding/binary"
	"io"
	"net/netip"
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
	p.runtime = &Runtime{}
	p.bound, p.family, p.local = true, sock.AF_INET, netip.MustParseAddrPort("127.0.0.1:9000")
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

func TestDatagramStopKeepsLateProgressAndIdentity(t *testing.T) {
	p := packetState(t)
	receipt := packetRecordForTest(t, p, 4)
	r := &p.records[p.head]
	p.Close()
	r.result.Done, r.result.Err = true, ErrClosed
	p.txToken, p.txCancel = 11, 12
	p.complete(packetSend, &uring.ExtCQE{Res: 4})
	s, ok := receipt.Observe()
	if !ok || s.Err != ErrClosed || !s.Released || s.Written != 4 || s.ObservedAt.IsZero() {
		t.Fatalf("late result: %+v", s)
	}
	if p.Retired() {
		t.Fatal("pending cancellation lost")
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
	p.complete(packetCancelWrite, &uring.ExtCQE{Res: -int32(zcall.ENOENT)})
	if !p.Retired() {
		t.Fatal("settled host retained")
	}
}

func TestDatagramInputLoanMetadataAndGeneration(t *testing.T) {
	p := packetState(t)
	b := &p.inputs[0]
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
	p.family = sock.AF_INET6
	p.local = netip.MustParseAddrPort("[::]:9000")
	peer := netip.MustParseAddrPort("[::ffff:127.0.0.1]:80")
	for _, c := range []struct {
		local string
		ok    bool
	}{{"127.0.0.1", true}, {"::ffff:127.0.0.1", true}, {"::1", false}, {"fe80::1%lo", false}} {
		path := DatagramPath{Peer: peer, Local: netip.MustParseAddr(c.local)}
		if got := p.validPath(path); got != c.ok {
			t.Fatalf("path %+v: %v", path, got)
		}
	}
	var b packetBuffer
	for _, flags := range []int32{0, zcall.MSG_CTRUNC} {
		b.msg.Flags = flags
		info := p.metadata(&b, time.Time{})
		if info.ECNKnown || info.ControlTruncated != (flags != 0) {
			t.Fatal(info)
		}
	}
}
