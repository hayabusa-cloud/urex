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
	"testing"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func packetFixture(t *testing.T, network string, o urex.DatagramOptions, middleware ...urex.Middleware) (*urex.Runtime, *urex.Datagrams, *net.UDPConn, *net.UDPAddr) {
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
