// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"encoding/binary"
	"net/netip"
	"strconv"
	"time"
	"unsafe"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

// Linux IP control types not currently exported by sock or zcall.
const (
	packetIPTOS          = 1
	packetIPInfo         = 8
	packetIPRecvTOS      = 13
	packetIPv6TClass     = 67
	packetIPv6RecvTClass = 66
)

type packetBuffer struct {
	data    []byte
	msg     uring.Msghdr
	iov     zcall.Iovec
	address sock.RawSockaddrAny
	control [128]byte
}

// BindFD transfers a bound IPv4 or IPv6 UDP socket to this host on success.
// It enables nonblocking I/O, destination packet information and received ECN.
// On failure the caller still owns the descriptor, although socket options may
// have changed. Do not close, rebind or otherwise use it after transfer.
func (p *Datagrams) BindFD(fd int32) error {
	if p.self != p || p.runtime == nil || p.closing || p.bound || p.runtime.isStopping() {
		return ErrClosed
	}
	if fd < 0 {
		return ErrInvalidParam
	}
	r := p.runtime
	if _, ok := r.connBufs[Conn(fd)]; ok {
		return ErrInvalidParam
	}
	if _, ok := r.listeners[Listener(fd)]; ok {
		return ErrInvalidParam
	}
	if r.timers.findByFD(fd) != nil {
		return ErrInvalidParam
	}
	for _, host := range r.datagrams {
		if host.fd == fd {
			return ErrInvalidParam
		}
	}
	f := iofd.FD(fd)
	typ, err := sock.GetSocketType(&f)
	if err != nil {
		return err
	}
	if typ != sock.SOCK_DGRAM {
		return ErrInvalidParam
	}
	var protocol int32
	length := uint32(4)
	if errno := zcall.Getsockopt(uintptr(fd), zcall.SOL_SOCKET, zcall.SO_PROTOCOL, unsafe.Pointer(&protocol), unsafe.Pointer(&length)); errno != 0 {
		return zcall.Errno(errno)
	}
	if protocol != sock.IPPROTO_UDP {
		return ErrInvalidParam
	}
	var address sock.RawSockaddrAny
	length = uint32(unsafe.Sizeof(address))
	if errno := zcall.Getsockname(uintptr(fd), unsafe.Pointer(&address), unsafe.Pointer(&length)); errno != 0 {
		return zcall.Errno(errno)
	}
	local, scope := packetAddress(&address, length)
	if !local.IsValid() || local.Port() == 0 {
		return ErrInvalidParam
	}
	if scope != 0 {
		local = netip.AddrPortFrom(local.Addr().WithZone(strconv.FormatUint(uint64(scope), 10)), local.Port())
	}
	family := int(address.Addr.Family)
	if err := f.SetNonblock(true); err != nil {
		return err
	}
	ipv4 := family == sock.AF_INET
	if family == sock.AF_INET6 {
		if err := enablePacketMetadata(fd, zcall.IPPROTO_IPV6, zcall.IPV6_RECVPKTINFO, packetIPv6RecvTClass); err != nil {
			return err
		}
		v6only, err := sock.GetIPv6Only(&f)
		if err != nil {
			return err
		}
		ipv4 = !v6only
	}
	if ipv4 {
		if err := enablePacketMetadata(fd, zcall.IPPROTO_IP, packetIPInfo, packetIPRecvTOS); err != nil {
			return err
		}
	}
	p.ipv4, p.ipv6 = ipv4, family == sock.AF_INET6
	p.fd, p.local, p.bound = fd, local, true
	return nil
}

func enablePacketMetadata(fd int32, level, info, ecn int) error {
	one := int32(1)
	for _, option := range [...]int{info, ecn} {
		if errno := zcall.Setsockopt(uintptr(fd), uintptr(level), uintptr(option), unsafe.Pointer(&one), unsafe.Sizeof(one)); errno != 0 {
			return zcall.Errno(errno)
		}
	}
	return nil
}

func packetAddress(raw *sock.RawSockaddrAny, length uint32) (netip.AddrPort, uint32) {
	switch raw.Addr.Family {
	case sock.AF_INET:
		if length < uint32(unsafe.Sizeof(sock.RawSockaddrInet4{})) {
			return netip.AddrPort{}, 0
		}
		a := (*sock.RawSockaddrInet4)(unsafe.Pointer(raw))
		port := binary.BigEndian.Uint16(unsafe.Slice((*byte)(unsafe.Pointer(&a.Port)), 2))
		return netip.AddrPortFrom(netip.AddrFrom4(a.Addr), port), 0
	case sock.AF_INET6:
		if length < uint32(unsafe.Sizeof(sock.RawSockaddrInet6{})) {
			return netip.AddrPort{}, 0
		}
		a := (*sock.RawSockaddrInet6)(unsafe.Pointer(raw))
		port := binary.BigEndian.Uint16(unsafe.Slice((*byte)(unsafe.Pointer(&a.Port)), 2))
		return netip.AddrPortFrom(netip.AddrFrom16(a.Addr), port), a.ScopeID
	}
	return netip.AddrPort{}, 0
}

func (p *Datagrams) validPath(path DatagramPath) bool {
	peer := path.Peer.Addr().Unmap()
	if !peer.IsValid() || peer.IsUnspecified() || path.Peer.Port() == 0 || path.Peer.Addr().Zone() != "" || path.ECN > 3 {
		return false
	}
	if peer.Is4() && !p.ipv4 || peer.Is6() && !p.ipv6 {
		return false
	}
	return !path.Local.IsValid() || path.Local.Zone() == "" && path.Local.Unmap().Is4() == peer.Is4()
}

func (b *packetBuffer) receive() {
	b.iov = zcall.Iovec{Base: unsafe.SliceData(b.data), Len: uint64(len(b.data))}
	b.msg = uring.Msghdr{Name: (*byte)(unsafe.Pointer(&b.address)), Namelen: uint32(unsafe.Sizeof(b.address)),
		Iov: &b.iov, Iovlen: 1, Control: &b.control[0], Controllen: uint64(len(b.control))}
}

func (b *packetBuffer) send(length int, path DatagramPath) {
	b.address = sock.RawSockaddrAny{}
	peer := path.Peer.Addr().Unmap()
	var size uint32
	if peer.Is4() {
		a := (*sock.RawSockaddrInet4)(unsafe.Pointer(&b.address))
		a.Family, a.Addr = sock.AF_INET, peer.As4()
		binary.BigEndian.PutUint16(unsafe.Slice((*byte)(unsafe.Pointer(&a.Port)), 2), path.Peer.Port())
		size = uint32(unsafe.Sizeof(*a))
	} else {
		a := (*sock.RawSockaddrInet6)(unsafe.Pointer(&b.address))
		a.Family, a.Addr, a.ScopeID = sock.AF_INET6, peer.As16(), path.Interface
		binary.BigEndian.PutUint16(unsafe.Slice((*byte)(unsafe.Pointer(&a.Port)), 2), path.Peer.Port())
		size = uint32(unsafe.Sizeof(*a))
	}
	clear(b.control[:])
	n := 0
	if peer.Is4() {
		if path.Local.IsValid() || path.Interface != 0 {
			data := b.cmsg(n, zcall.IPPROTO_IP, packetIPInfo, 12)
			binary.NativeEndian.PutUint32(data, path.Interface)
			if path.Local.IsValid() {
				ip := path.Local.As4()
				copy(data[4:8], ip[:])
			}
			n += 32
		}
		binary.NativeEndian.PutUint32(b.cmsg(n, zcall.IPPROTO_IP, packetIPTOS, 4), uint32(path.ECN))
		n += 24
	} else {
		if path.Local.IsValid() || path.Interface != 0 {
			data := b.cmsg(n, zcall.IPPROTO_IPV6, zcall.IPV6_PKTINFO, 20)
			if path.Local.IsValid() {
				ip := path.Local.As16()
				copy(data[:16], ip[:])
			}
			binary.NativeEndian.PutUint32(data[16:], path.Interface)
			n += 40
		}
		binary.NativeEndian.PutUint32(b.cmsg(n, zcall.IPPROTO_IPV6, packetIPv6TClass, 4), uint32(path.ECN))
		n += 24
	}
	b.iov = zcall.Iovec{Base: unsafe.SliceData(b.data), Len: uint64(length)}
	b.msg = uring.Msghdr{Name: (*byte)(unsafe.Pointer(&b.address)), Namelen: size,
		Iov: &b.iov, Iovlen: 1, Control: &b.control[0], Controllen: uint64(n)}
}

func (b *packetBuffer) cmsg(offset, level, typ, size int) []byte {
	h := b.control[offset:]
	binary.NativeEndian.PutUint64(h, uint64(16+size))
	binary.NativeEndian.PutUint32(h[8:], uint32(level))
	binary.NativeEndian.PutUint32(h[12:], uint32(typ))
	return h[16 : 16+size]
}

func (p *Datagrams) metadata(b *packetBuffer, now time.Time) DatagramInfo {
	peer, scope := packetAddress(&b.address, b.msg.Namelen)
	info := DatagramInfo{DatagramPath: DatagramPath{Peer: peer, Interface: scope},
		ObservedAt: now, Truncated: b.msg.Flags&zcall.MSG_TRUNC != 0, ControlTruncated: b.msg.Flags&zcall.MSG_CTRUNC != 0}
	if local := p.local.Addr().WithZone(""); local.IsValid() && !local.Unmap().IsUnspecified() {
		info.Local, info.LocalKnown = local, true
	}
	control := b.control[:min(b.msg.Controllen, uint64(len(b.control)))]
	for len(control) >= 16 {
		size := binary.NativeEndian.Uint64(control)
		if size < 16 || size > uint64(len(control)) {
			break
		}
		level, typ := binary.NativeEndian.Uint32(control[8:]), binary.NativeEndian.Uint32(control[12:])
		data := control[16:size]
		switch {
		case level == zcall.IPPROTO_IP && typ == packetIPInfo && len(data) >= 12:
			info.Interface = binary.NativeEndian.Uint32(data)
			info.Local, info.LocalKnown = netip.AddrFrom4([4]byte(data[8:12])), true
		case level == zcall.IPPROTO_IPV6 && typ == zcall.IPV6_PKTINFO && len(data) >= 20:
			info.Interface = binary.NativeEndian.Uint32(data[16:])
			info.Local, info.LocalKnown = netip.AddrFrom16([16]byte(data[:16])), true
		case level == zcall.IPPROTO_IP && typ == packetIPTOS && len(data) >= 1:
			info.ECN, info.ECNKnown = data[0]&3, true
		case level == zcall.IPPROTO_IPV6 && typ == packetIPv6TClass && len(data) >= 4:
			info.ECN, info.ECNKnown = uint8(binary.NativeEndian.Uint32(data)&3), true
		}
		next := (size + 7) &^ 7
		if next > uint64(len(control)) {
			break
		}
		control = control[next:]
	}
	return info
}
