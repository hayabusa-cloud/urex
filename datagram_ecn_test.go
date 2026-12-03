// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex_test

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"
	"unsafe"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func TestDatagramWireECN(t *testing.T) {
	for _, tc := range []struct {
		name             string
		v6socket, v6peer bool
		group            netip.Addr
	}{
		{name: "IPv4"},
		{name: "IPv6", v6socket: true, v6peer: true},
		{name: "IPv4 on dual stack", v6socket: true},
		{name: "IPv4 broadcast reply", group: netip.MustParseAddr("127.255.255.255")},
		{name: "IPv4 multicast reply", group: netip.MustParseAddr("239.9.8.7")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var info urex.DatagramInfo
			received := false
			host, err := urex.NewDatagrams(urex.DatagramOptions{Receives: 1, Records: 1, MaxPacket: 8, OnPacket: func(view urex.PacketView) {
				if string(view.Bytes()) != "q" {
					t.Fatalf("received %q", view.Bytes())
				}
				info, received = view.Info(), true
			}})
			if err != nil {
				t.Fatal(err)
			}
			opts := urex.DefaultRuntimeOptions()
			opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18 }}
			rt, err := urex.NewRuntime(host.Middleware()(urex.NoopHandler{}), opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := rt.Shutdown(); err != nil {
					t.Error(err)
				}
			})
			s, err := sock.NewNetUDPSocket(tc.v6socket)
			if err != nil {
				t.Fatal(err)
			}
			var bound sock.Sockaddr = sock.NewSockaddrInet4([4]byte{}, 0)
			if tc.v6socket {
				if err = sock.SetIPv6Only(s.FD(), tc.v6peer); err != nil {
					s.Close()
					t.Fatal(err)
				}
				bound = sock.NewSockaddrInet6([16]byte{}, 0, 0)
			}
			if err = s.Bind(bound); err != nil {
				s.Close()
				t.Fatal(err)
			}
			loopback4 := [4]byte{127, 0, 0, 1}
			if tc.group.IsMulticast() {
				if err = sock.JoinMulticast4(s.FD(), tc.group.As4(), loopback4); err != nil {
					s.Close()
					t.Fatal(err)
				}
			}
			if err = host.BindFD(int32(s.FD().Raw())); err != nil {
				s.Close()
				t.Fatal(err)
			}
			if err = rt.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			network, ip := "udp4", net.IPv4(127, 0, 0, 1)
			level, setMark, recvMark := zcall.IPPROTO_IP, 1, 13 // IP_TOS, IP_RECVTOS
			if tc.v6peer {
				network, ip = "udp6", net.IPv6loopback
				level, setMark, recvMark = zcall.IPPROTO_IPV6, 67, 66 // IPV6_TCLASS, IPV6_RECVTCLASS
			}
			peer, err := net.ListenUDP(network, &net.UDPAddr{IP: ip})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			raw, err := peer.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			option := func(level, opt int, value int32) {
				t.Helper()
				var errno uintptr
				err := raw.Control(func(fd uintptr) {
					errno = zcall.Setsockopt(fd, uintptr(level), uintptr(opt), unsafe.Pointer(&value), unsafe.Sizeof(value))
				})
				if err != nil || errno != 0 {
					t.Fatal(err, errno)
				}
			}
			option(level, recvMark, 1)
			destination := &net.UDPAddr{IP: ip, Port: int(host.LocalAddr().Port())}
			if tc.group.IsValid() {
				destination.IP = net.IP(tc.group.AsSlice())
				if tc.group.IsMulticast() {
					var optErr error
					err := raw.Control(func(fd uintptr) {
						f := iofd.FD(fd)
						optErr = sock.SetMulticastInterface(&f, loopback4)
					})
					if err != nil || optErr != nil {
						t.Fatal(err, optErr)
					}
				} else {
					option(zcall.SOL_SOCKET, zcall.SO_BROADCAST, 1)
				}
			}
			sendAndCheck := func(path urex.DatagramPath) {
				t.Helper()
				d, err := host.Borrow(1)
				if err != nil {
					t.Fatal(err)
				}
				d.Bytes()[0] = 'r'
				record, err := d.Commit(1, path)
				if err != nil {
					_ = d.Abort()
					t.Fatalf("commit for peer %v with source %v: %v", path.Peer, path.Local, err)
				}
				receipt, err := host.TrySend(record)
				if err != nil {
					t.Fatal(err)
				}
				pollLifetimeUntil(t, rt, func() bool { r, ok := receipt.Observe(); return ok && r.Released })
				if r, _ := receipt.Observe(); r.Err != nil || !r.Done || r.Written != 1 {
					t.Fatal(r)
				}
				if err := receipt.Return(); err != nil {
					t.Fatal(err)
				}
				if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
				var data [8]byte
				var ctrl [64]byte
				n, oob, flags, from, err := peer.ReadMsgUDP(data[:], ctrl[:])
				if err != nil || n != 1 || data[0] != 'r' || flags&zcall.MSG_CTRUNC != 0 || oob < 17 {
					t.Fatal(n, oob, flags, err)
				}
				if !from.IP.Equal(ip) || from.Port != int(host.LocalAddr().Port()) {
					t.Fatalf("reply source %v, want %v port %d", from, ip, host.LocalAddr().Port())
				}
				size := binary.NativeEndian.Uint64(ctrl[:8])
				if size < 17 || size > uint64(oob) || int(binary.NativeEndian.Uint32(ctrl[8:12])) != level || int(binary.NativeEndian.Uint32(ctrl[12:16])) != setMark {
					t.Fatalf("unexpected peer control %x", ctrl[:oob])
				}
				wire := ctrl[16]
				if tc.v6peer {
					if size < 20 {
						t.Fatal("short IPv6 traffic class")
					}
					wire = uint8(binary.NativeEndian.Uint32(ctrl[16:20]))
				}
				if wire&3 != path.ECN {
					t.Fatalf("peer ECN %d, requested %d", wire&3, path.ECN)
				}
			}
			if !tc.v6peer && !tc.group.IsValid() {
				addr := peer.LocalAddr().(*net.UDPAddr).AddrPort()
				ip4 := addr.Addr().Unmap()
				for _, ip := range []netip.Addr{ip4, netip.AddrFrom16(ip4.As16())} {
					sendAndCheck(urex.DatagramPath{Peer: netip.AddrPortFrom(ip, addr.Port()), Local: ip, ECN: 3})
				}
			}
			if tc.v6peer {
				d, err := host.Borrow(1)
				if err != nil {
					t.Fatal(err)
				}
				for _, addr := range []string{"127.0.0.1:9", "[::ffff:127.0.0.1]:9"} {
					if packet, err := d.Commit(1, urex.DatagramPath{Peer: netip.MustParseAddrPort(addr)}); err != urex.ErrInvalidParam {
						if err == nil {
							_ = packet.Return()
						} else {
							_ = d.Abort()
						}
						t.Fatalf("IPv6-only commit for peer %s returned %v, want ErrInvalidParam", addr, err)
					}
				}
				if err := d.Abort(); err != nil {
					t.Fatal(err)
				}
			}
			for _, mark := range []uint8{0, 2} {
				received = false
				option(level, setMark, int32(mark))
				if _, err := peer.WriteToUDP([]byte("q"), destination); err != nil {
					t.Fatal(err)
				}
				pollLifetimeUntil(t, rt, func() bool { return received })
				if !info.ECNKnown || info.ECN != mark || !info.LocalKnown || info.ControlTruncated || info.Peer.Addr().Is4In6() != (tc.v6socket && !tc.v6peer) {
					t.Fatalf("incoming ECN %d, info %+v", mark, info)
				}
				path := info.DatagramPath
				if tc.group.IsValid() {
					if info.Local != tc.group || info.Interface == 0 {
						t.Fatalf("received on %v, interface %d, want destination %v and receiving interface", info.Local, info.Interface, tc.group)
					}
					path = urex.DatagramPath{Peer: info.Peer, Interface: info.Interface}
				}
				path.ECN = 2 - mark
				sendAndCheck(path)
			}
		})
	}
}
