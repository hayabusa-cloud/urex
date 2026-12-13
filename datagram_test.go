// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"testing"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func TestDatagramBoundIPv6Scope(t *testing.T) {
	loop, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	p, err := urex.NewDatagrams(urex.DatagramOptions{Receives: 1, Records: 1, MaxPacket: 8})
	if err != nil {
		t.Fatal(err)
	}
	policyRuntime(t, nil, p.Middleware()(urex.NoopHandler{}), false)
	s, err := sock.NewNetUDPSocket(true)
	if err != nil {
		t.Fatal(err)
	}
	// A link-local multicast bind carries a real scope even on loopback.
	ip := netip.MustParseAddr("ff02::1")
	if err := s.Bind(sock.NewSockaddrInet6(ip.As16(), 0, uint32(loop.Index))); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if err := p.BindFD(int32(s.FD().Raw())); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if got := p.LocalAddr(); got.Addr() != ip.WithZone(strconv.Itoa(loop.Index)) || got.Port() == 0 {
		t.Fatalf("LocalAddr() = %v, want %v with zone %d and a bound port", got, ip, loop.Index)
	}
}

func packetFixture(t testing.TB, network string, o urex.DatagramOptions, middleware ...urex.Middleware) (*urex.Runtime, *urex.Datagrams, *net.UDPConn, *net.UDPAddr) {
	t.Helper()
	p, err := urex.NewDatagrams(o)
	if err != nil {
		t.Fatal(err)
	}
	opts := urex.DefaultRuntimeOptions()
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	rt, err := urex.NewRuntime(urex.Apply(p.Middleware()(urex.NoopHandler{}), middleware...), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	ip := net.IPv4zero
	peerIP := net.IPv4(127, 0, 0, 1)
	if network == "udp6" {
		ip, peerIP = net.IPv6zero, net.IPv6loopback
	}
	s, err := sock.ListenUDP(network, &sock.UDPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.BindFD(int32(s.FD().Raw())); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP(network, &net.UDPAddr{IP: peerIP})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return rt, p, peer, &net.UDPAddr{IP: peerIP, Port: int(p.LocalAddr().Port())}
}

func TestDatagramReceiveAfterLoanReturn(t *testing.T) {
	var loans []urex.PacketLoan
	rt, host, peer, dest := packetFixture(t, "udp4", urex.DatagramOptions{Receives: 2,
		OnPacket: func(v urex.PacketView) {
			loan, err := v.Retain()
			if err != nil {
				t.Fatal(err)
			}
			loans = append(loans, loan)
			if len(loans) == 1 {
				if err := loan.Return(); err != nil {
					t.Fatal(err)
				}
			}
		},
	})
	t.Cleanup(func() {
		for _, loan := range loans {
			if _, live := loan.View(); live {
				_ = loan.Return()
			}
		}
	})
	for i := range 4 {
		if _, err := peer.WriteToUDP([]byte{byte(i)}, dest); err != nil {
			t.Fatal(err)
		}
		if i < 3 {
			pollLifetimeUntil(t, rt, func() bool { return len(loans) == i+1 })
		}
	}
	// Both slots are held. The first callback's inline return must not have
	// made its slot available twice.
	if err := rt.Poll(); err != urex.ErrWouldBlock || len(loans) != 3 {
		t.Fatalf("poll with both inputs retained = %v, delivered %d", err, len(loans))
	}
	if err := loans[1].Return(); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return len(loans) == 4 })
	for i := 2; i < 4; i++ {
		v, live := loans[i].View()
		if !live || !bytes.Equal(v.Bytes(), []byte{byte(i)}) {
			t.Fatalf("loan %d lost its packet", i)
		}
	}
	if loans[0].Return() != urex.ErrClosed || loans[1].Return() != urex.ErrClosed {
		t.Fatal("an old loan released a later packet")
	}
	host.Close()
	if err := rt.Poll(); err != nil || loans[3].Return() != nil || host.Retired() {
		t.Fatal("host retired before its last loan returned")
	}
	if err := loans[2].Return(); err != nil || !host.Retired() {
		t.Fatal("last loan did not settle host retirement")
	}
}

func BenchmarkDatagramPollRetainedInputs(b *testing.B) {
	for _, slots := range []int{1, 64, 1024} {
		b.Run(strconv.Itoa(slots), func(b *testing.B) {
			loans := make([]urex.PacketLoan, 0, slots)
			rt, _, peer, dest := packetFixture(b, "udp4", urex.DatagramOptions{Receives: slots, MaxPacket: 1,
				OnPacket: func(v urex.PacketView) {
					loan, err := v.Retain()
					if err != nil {
						b.Fatal(err)
					}
					loans = append(loans, loan)
				},
			})
			b.Cleanup(func() {
				for _, loan := range loans {
					if err := loan.Return(); err != nil {
						b.Error(err)
					}
				}
			})
			for i := range slots {
				if _, err := peer.WriteToUDP([]byte{0}, dest); err != nil {
					b.Fatal(err)
				}
				pollLifetimeUntil(b, rt, func() bool { return len(loans) == i+1 })
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := rt.Poll(); err != urex.ErrWouldBlock {
					b.Fatal(err)
				}
			}
		})
	}
}

func bindUDP4Host(t *testing.T, host *urex.Datagrams) {
	t.Helper()
	// The two hosts are distinguished by port, so bind the second without reuse.
	s, err := sock.NewNetUDPSocket(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Bind(sock.NewSockaddrInet4([4]byte{}, 0)); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if err := host.BindFD(int32(s.FD().Raw())); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
}

func holdOrdinaryContexts(t *testing.T, rt *urex.Runtime) {
	t.Helper()
	ring := rt.Ring()
	var held []*uring.ExtSQE
	for ext := ring.ExtSQE(); ext != nil; ext = ring.ExtSQE() {
		held = append(held, ext)
	}
	t.Cleanup(func() {
		for _, ext := range held {
			ring.PutExtSQE(ext)
		}
	})
}

func TestDatagramReceiveWithNoOrdinaryContext(t *testing.T) {
	var queuedData, attemptData string
	attempt, err := urex.NewDatagrams(urex.DatagramOptions{Attempts: true, Receives: 1,
		OnPacket: func(v urex.PacketView) { attemptData += string(v.Bytes()) },
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, queued, peer, dest := packetFixture(t, "udp4", urex.DatagramOptions{Receives: 1,
		OnPacket: func(v urex.PacketView) { queuedData += string(v.Bytes()) },
	}, attempt.Middleware())
	bindUDP4Host(t, attempt)
	holdOrdinaryContexts(t, rt)

	// Alternate the busy socket. Each receive must rearm while its neighbor stays idle.
	hosts := []struct {
		host *urex.Datagrams
		data *string
	}{{attempt, &attemptData}, {queued, &queuedData}}
	for i, b := range []byte("ab") {
		for _, h := range hosts {
			dest.Port = int(h.host.LocalAddr().Port())
			if _, err := peer.WriteToUDP([]byte{b}, dest); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return len(*h.data) == i+1 })
		}
	}
	if queuedData != "ab" || attemptData != "ab" {
		t.Fatalf("queued host received %q, attempt host received %q", queuedData, attemptData)
	}
	queued.Close()
	attempt.Close()
	pollLifetimeUntil(t, rt, func() bool { return queued.Retired() && attempt.Retired() })
}

func TestQueuedDatagramsWithNoOrdinaryContext(t *testing.T) {
	completed := 0
	options := urex.DatagramOptions{Records: 2, OnReceipt: func(receipt urex.PacketReceipt) {
		result, ok := receipt.Observe()
		if !ok || !result.Done || !result.Released || result.Err != nil || result.Written != 1 {
			t.Errorf("send result: %+v, valid %v", result, ok)
		}
		if err := receipt.Return(); err != nil {
			t.Error(err)
		}
		completed++
	}}
	second, err := urex.NewDatagrams(options)
	if err != nil {
		t.Fatal(err)
	}
	rt, first, peer, _ := packetFixture(t, "udp4", options, second.Middleware())
	bindUDP4Host(t, second)
	holdOrdinaryContexts(t, rt)
	for _, host := range []*urex.Datagrams{first, second} {
		for _, b := range []byte("ab") {
			if _, err := host.TrySend(sealPacket(t, host, peer, []byte{b})); err != nil {
				t.Fatal(err)
			}
		}
	}
	pollLifetimeUntil(t, rt, func() bool { return completed == 4 })
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	byPort := make(map[uint16]string)
	for range 4 {
		var data [2]byte
		n, from, err := peer.ReadFromUDPAddrPort(data[:])
		if err != nil {
			t.Fatal(err)
		}
		byPort[from.Port()] += string(data[:n])
	}
	for _, host := range []*urex.Datagrams{first, second} {
		if got := byPort[host.LocalAddr().Port()]; got != "ab" {
			t.Fatalf("host %v sent %q, want ab", host.LocalAddr(), got)
		}
	}
}

func TestDatagramsAddressedEmptyTruncatedAndRetained(t *testing.T) {
	for _, network := range []string{"udp4", "udp6"} {
		t.Run(network, func(t *testing.T) {
			var loan urex.PacketLoan
			var metadata []urex.DatagramInfo
			var lengths []int
			completed := 0
			rt, p, peer, destination := packetFixture(t, network, urex.DatagramOptions{Receives: 2, Records: 3, MaxPacket: 64,
				OnPacket: func(v urex.PacketView) {
					metadata = append(metadata, v.Info())
					lengths = append(lengths, len(v.Bytes()))
					if len(v.Bytes()) != cap(v.Bytes()) || len(v.Control()) != cap(v.Control()) {
						t.Error("unclipped borrow")
					}
					if len(metadata) == 1 {
						var err error
						loan, err = v.Retain()
						if err != nil {
							t.Error(err)
						}
					}
				},
				OnReceipt: func(receipt urex.PacketReceipt) {
					result, ok := receipt.Observe()
					if !ok || !result.Done || !result.Released || result.Err != nil || result.ObservedAt.IsZero() {
						t.Errorf("receipt: %+v %v", result, ok)
					}
					completed++
					if err := receipt.Return(); err != nil {
						t.Error(err)
					}
				},
				OnError: func(err error) { t.Errorf("host: %v", err) },
			})
			for i, data := range [][]byte{[]byte("held"), nil, bytes.Repeat([]byte{'x'}, 80)} {
				if _, err := peer.WriteToUDP(data, destination); err != nil {
					t.Fatal(err)
				}
				pollLifetimeUntil(t, rt, func() bool { return len(metadata) == i+1 })
			}
			peerAddr := peer.LocalAddr().(*net.UDPAddr).AddrPort()
			for i, info := range metadata {
				if info.Peer != peerAddr || !info.LocalKnown || info.Local.IsUnspecified() || info.Interface == 0 || !info.ECNKnown || info.ECN != 0 || info.ControlTruncated || info.ObservedAt.IsZero() {
					t.Fatalf("metadata %d: %+v", i, info)
				}
			}
			if lengths[0] != 4 || lengths[1] != 0 || lengths[2] != 64 || !metadata[2].Truncated {
				t.Fatalf("boundaries: %v %+v", lengths, metadata[2])
			}
			v, ok := loan.View()
			if !ok || string(v.Bytes()) != "held" || v.Info() != metadata[0] || len(v.Control()) == 0 {
				t.Fatal("retained packet changed")
			}
			wire := [][]byte{nil, []byte("reply"), bytes.Repeat([]byte{'z'}, 64)}
			for _, data := range wire {
				d, err := p.Borrow(len(data))
				if err != nil {
					t.Fatal(err)
				}
				copy(d.Bytes(), data)
				r, err := d.Commit(len(data), metadata[0].DatagramPath)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := p.TrySend(r); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := p.Borrow(1); err != urex.ErrWouldBlock {
				t.Fatalf("capacity: %v", err)
			}
			pollLifetimeUntil(t, rt, func() bool { return completed == 3 })
			_ = peer.SetReadDeadline(time.Now().Add(time.Second))
			var data [128]byte
			for _, want := range wire {
				n, from, err := peer.ReadFromUDP(data[:])
				if err != nil || !bytes.Equal(data[:n], want) || from.Port != destination.Port {
					t.Fatalf("packet: %q from %v, %v", data[:n], from, err)
				}
			}
			if err := loan.Return(); err != nil {
				t.Fatal(err)
			}
			p.Close()
			pollLifetimeUntil(t, rt, p.Retired)
		})
	}
}

func TestDatagramsCloseBeforeFirstPoll(t *testing.T) {
	var notified []urex.PacketReceipt
	rt, p, peer, _ := packetFixture(t, "udp4", urex.DatagramOptions{
		Records:   2,
		OnReceipt: func(r urex.PacketReceipt) { notified = append(notified, r) },
	})
	var queued [2]urex.PacketReceipt
	for i := range queued {
		r, err := p.TrySend(sealPacket(t, p, peer, []byte{byte(i)}))
		if err != nil {
			t.Fatal(err)
		}
		queued[i] = r
	}
	p.Close()
	for range queued {
		if len(notified) == len(queued) {
			break
		}
		if err := rt.Poll(); err != nil {
			t.Fatalf("draining queued packets: %v", err)
		}
	}
	if !slices.Equal(notified, queued[:]) {
		t.Fatalf("receipt order = %v, want %v", notified, queued)
	}
	for i, r := range queued {
		s, ok := r.Observe()
		if !ok || !s.Done || !s.Released || s.Err != urex.ErrClosed || s.Written != 0 || !s.ObservedAt.IsZero() {
			t.Fatalf("unsubmitted packet %d: %+v, valid = %v", i, s, ok)
		}
		if p.Retired() {
			t.Fatalf("retired before return of receipt %d", i)
		}
		if err := r.Return(); err != nil {
			t.Fatal(err)
		}
	}
	if !p.Retired() {
		t.Fatal("host still live after both receipts returned")
	}
}

func TestDatagramsShutdownRetainsCallerObligations(t *testing.T) {
	var loan urex.PacketLoan
	var receipt urex.PacketReceipt
	gotInput, gotOutput := false, false
	rt, p, peer, destination := packetFixture(t, "udp4", urex.DatagramOptions{Receives: 1, Records: 1,
		OnPacket: func(v urex.PacketView) {
			var err error
			loan, err = v.Retain()
			if err != nil {
				t.Error(err)
			}
			gotInput = true
		},
		OnReceipt: func(r urex.PacketReceipt) { receipt = r; gotOutput = true },
	})
	if _, err := peer.WriteToUDP([]byte("retained"), destination); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return gotInput })
	d, err := p.Borrow(0)
	if err != nil {
		t.Fatal(err)
	}
	packet, err := d.Commit(0, urex.DatagramPath{Peer: peer.LocalAddr().(*net.UDPAddr).AddrPort()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.TrySend(packet); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return gotOutput })
	if err := rt.Shutdown(); err != urex.ErrDrainTimeout || p.Retired() {
		t.Fatalf("premature retirement: %v", err)
	}
	if v, ok := loan.View(); !ok || string(v.Bytes()) != "retained" {
		t.Fatal("shutdown released loan")
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
	if err := loan.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil || !p.Retired() {
		t.Fatalf("retirement: %v", err)
	}
}

func TestDatagramsRejectInvalidProvisioning(t *testing.T) {
	for _, o := range []urex.DatagramOptions{{Records: -1}, {Receives: -1}, {MaxPacket: -1}, {MaxPacket: 65536}} {
		if _, err := urex.NewDatagrams(o); err != urex.ErrInvalidParam {
			t.Fatalf("options: %v", err)
		}
	}
	p, err := urex.NewDatagrams(urex.DatagramOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Borrow(1); err != urex.ErrClosed {
		t.Fatal("unbound borrow")
	}
	if p.LocalAddr() != (netip.AddrPort{}) || p.Retired() {
		t.Fatal("unbound state")
	}
	p.Close()
	if !p.Retired() {
		t.Fatal("empty close")
	}
}
