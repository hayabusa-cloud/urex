// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex

import (
	"bytes"
	"testing"
	"unsafe"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func TestFramedSendKeepsIssuedReceipt(t *testing.T) {
	for _, order := range []string{"queue before submit", "queue after submit"} {
		t.Run(order, func(t *testing.T) {
			h := newNativeWireHarness(t, false)
			rt, f := h.rt, h.rt.opts.Framed
			c := &f.conns[0]
			f.options.OnReceipt = nil
			head := queueNativeByte(t, f, c.endpoint)
			charge := c.records[head.accepted.slot].charge
			var sibling Receipt
			if order == "queue before submit" {
				sibling = queueNativeByte(t, f, c.endpoint)
			}
			if err := rt.Poll(); err != nil {
				t.Fatal(err)
			}
			if !c.records[head.accepted.slot].host {
				t.Fatal("the submitted SEND must hold the first receipt")
			}
			if order == "queue after submit" {
				sibling = queueNativeByte(t, f, c.endpoint)
			}
			r := &c.records[c.head]
			if c.head != head.accepted.slot || r.next != sibling.accepted.slot || r.charge != charge ||
				r.generation != head.accepted.generation || !r.host || c.records[sibling.accepted.slot].host {
				t.Fatal("appending a sibling changed ownership of the submitted SEND")
			}
			if err := head.Return(); err != ErrWouldBlock {
				t.Fatalf("return while posted = %v", err)
			}
			f.options.OnReceipt = func(got Receipt) {
				if got != head && got != sibling {
					t.Fatal("unknown receipt")
				}
				if got == sibling {
					if _, alive := head.Observe(); alive {
						t.Fatal("sibling completed before the head was returned")
					}
				}
				if result, ok := got.Observe(); !ok || !result.Done || !result.Released || result.Err != nil || result.Written != 1 {
					t.Fatalf("completed receipt = %+v, live = %t", result, ok)
				}
				if err := got.Return(); err != nil {
					t.Fatal(err)
				}
			}
			pollNativeUntil(t, rt, func() bool { _, alive := sibling.Observe(); return !alive })
			if err := head.Return(); err != ErrClosed {
				t.Fatalf("second return = %v", err)
			}
		})
	}
}

// Inspect the retained SQE only while its route still owns the extension.
// The expected payload addresses come from the producer before it seals.
func TestFramedPublishedSend(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prefix     []int32
		stop       bool
		stopOffset int
	}{
		{name: "complete"},
		{name: "stop during header", stop: true},
		{name: "stop during payload", stop: true, stopOffset: 3},
		{name: "short header then retry", prefix: []int32{1, -int32(zcall.EAGAIN)}},
		{name: "short payload then retry", prefix: []int32{3, 4091, -int32(zcall.EAGAIN)}},
		{name: "retry before final byte", prefix: []int32{3, 8192, 8, -int32(zcall.EAGAIN)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newNativeWireHarness(t, false)
			rt, f := h.rt, h.rt.opts.Framed
			c := &f.conns[0]
			e := c.endpoint
			fd := int32(e.owner.lookup(e).admission.Conn)
			f.options.OnReceipt = nil
			sibling := queueNativeByte(t, f, e)
			pollNativeUntil(t, rt, func() bool { s, _ := sibling.Observe(); return s.Released })
			const committed = 8201
			d, err := f.Borrow(e, 9000)
			if err != nil {
				t.Fatal(err)
			}
			payload := make([]byte, committed)
			for i := range payload {
				payload[i] = byte(i*7 + i/8192 + 1)
			}
			address := func(b []byte) uint64 { return uint64(uintptr(unsafe.Pointer(unsafe.SliceData(b)))) }
			bases := [2]uint64{address(d.Bytes(0)), address(d.Bytes(1))}
			head := copy(d.Bytes(0), payload)
			copy(d.Bytes(1), payload[head:])
			record, err := d.Commit(committed)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := f.TrySend(e, record)
			if err != nil {
				t.Fatal(err)
			}
			r := &c.records[receipt.accepted.slot]
			header := []byte{254, 0x20, 0x09}
			// Script host outcomes before the first real submission. The peer
			// will receive exactly the suffix sent by the actual kernel SQEs.
			credited := 0
			for _, res := range tc.prefix {
				if r.host || c.head != receipt.accepted.slot {
					t.Fatal("scripted completion needs an idle queue head")
				}
				r.host = true
				f.written(c, &uring.CQEView{Res: res})
				if res > 0 {
					credited += int(res)
				}
				if result, ok := receipt.Observe(); !ok || result.Done || r.host || r.offset != credited {
					t.Fatalf("completion %d left receipt %+v at offset %d, want %d", res, result, r.offset, credited)
				}
			}
			var seen [3]bool
			check := func() takt.Token {
				t.Helper()
				var found takt.Token
				rt.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
					if route.kind != runtimeRouteSend || route.fd != fd {
						return true
					}
					if found != 0 || !r.host {
						t.Fatal("send route lacks an exclusive live record")
					}
					found = tok
					pos := r.offset
					base, size := address(r.header[:]), len(header)
					if pos < size {
						seen[0] = true
					} else {
						pos -= len(header)
						block := pos / 8192
						base, size = bases[block], min(8192, committed-block*8192)
						seen[1+block] = true
						pos %= 8192
					}
					sqe := uring.ViewExtSQE(uring.SQEContext(tok).ExtSQE())
					if sqe.Flags() != 0 || sqe.IoPrio() != 0 || sqe.Off() != 0 || sqe.UFlags() != 0 {
						t.Fatalf("unexpected ordinary SEND modifiers: flags=%x ioprio=%x off=%x msg_flags=%x",
							sqe.Flags(), sqe.IoPrio(), sqe.Off(), sqe.UFlags())
					}
					if sqe.Opcode() != uring.IORING_OP_SEND || sqe.RawFD() != fd || sqe.UserData() != uint64(tok) ||
						sqe.Addr() != base+uint64(pos) || sqe.Len() != uint32(size-pos) {
						t.Fatalf("offset %d: SEND fd=%d token=%x addr=%x len=%d; want fd=%d token=%x addr=%x len=%d",
							r.offset, sqe.RawFD(), sqe.UserData(), sqe.Addr(), sqe.Len(), fd, tok, base+uint64(pos), size-pos)
					}
					return true
				})
				if (found != 0) != r.host {
					t.Fatal("route and record disagree about outstanding SEND")
				}
				return found
			}
			pollNativeUntil(t, rt, func() bool {
				posted := check() != 0
				return r.result.Released || tc.stop && posted && r.offset >= tc.stopOffset
			})
			if tc.stop {
				target := check()
				spare, err := f.Borrow(e, 8193)
				if err != nil {
					t.Fatal(err)
				}
				checkBytes := func() {
					t.Helper()
					if !bytes.Equal(r.header[:r.headerLen], header) ||
						!bytes.Equal(c.blocks[r.blocks[0]][:], payload[:head]) ||
						!bytes.Equal(c.blocks[r.blocks[1]][:committed-head], payload[head:]) {
						t.Fatal("sibling write changed the stopped frame before target completion")
					}
				}
				var held, released bool
				f.options.OnReceipt = func(got Receipt) {
					s, ok := got.Observe()
					if got != receipt || !ok || !s.Done || s.Err != ErrClosed {
						t.Fatalf("unexpected stop receipt %+v", s)
					}
					if s.Released {
						released = true
						return
					}
					if held || target == 0 || check() != target || got.Return() != ErrWouldBlock {
						t.Fatal("target lost before its terminal completion")
					}
					held = true
					for segment, length := range [2]int{8192, 1} {
						view := spare.Bytes(segment)
						if len(view) != length {
							t.Fatalf("sibling segment %d has length %d, want %d", segment, len(view), length)
						}
						for i := range view {
							view[i] = 0xcc
						}
					}
					checkBytes()
					sealed, err := spare.Commit(8193)
					if err != nil {
						t.Fatal(err)
					}
					checkBytes()
					if err := sealed.Return(); err != nil {
						t.Fatal(err)
					}
					if err := sibling.Return(); err != nil {
						t.Fatal(err)
					}
					checkBytes()
					if check() != target || rt.Poll() != ErrWouldBlock {
						t.Fatal("sibling return or reentry disturbed the stopped target")
					}
				}
				if err := f.Abort(e); err != nil || !held {
					t.Fatalf("Abort = %v, observed live target = %t", err, held)
				}
				pollNativeUntil(t, rt, func() bool { return released })
			} else {
				if err := sibling.Return(); err != nil {
					t.Fatal(err)
				}
				if r.result.Err != nil || r.result.Written != committed {
					t.Fatalf("unexpected completed receipt %+v", r.result)
				}
			}
			if check() != 0 {
				t.Fatal("terminal receipt still has a SEND route")
			}
			wantSlices := [3]bool{credited < len(header), credited < len(header)+head && (!tc.stop || tc.stopOffset >= len(header)), !tc.stop}
			if seen != wantSlices {
				t.Fatalf("after %d credited bytes observed slices %v, want %v", credited, seen, wantSlices)
			}
			// The first record contributed the two bytes 01 78.
			wire := append(header, payload...)
			if r.offset < credited || r.offset > len(wire) || r.result.Written != max(0, r.offset-len(header)) {
				t.Fatalf("invalid credited wire offset %d with receipt %+v", r.offset, r.result)
			}
			want := append([]byte{1, 'x'}, wire[credited:r.offset]...)
			got := make([]byte, len(want))
			read := 0
			pollNativeUntil(t, rt, func() bool {
				n, err := h.peer.Read(got[read:])
				if err != nil && err != ErrWouldBlock {
					t.Fatal(err)
				}
				read += n
				return read == len(got)
			})
			if !bytes.Equal(got, want) {
				t.Fatalf("peer bytes differ at credited payload length %d", r.result.Written)
			}
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
