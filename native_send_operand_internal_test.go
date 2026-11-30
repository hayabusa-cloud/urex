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
)

// Inspect the retained SQE only while its route still owns the extension.
// The expected payload addresses come from the producer before it seals.
func TestFramedPublishedSend(t *testing.T) {
	for _, mode := range []string{"complete", "stop during payload"} {
		t.Run(mode, func(t *testing.T) {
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
			r := &c.records[receipt.slot]
			header := []byte{254, 0x20, 0x09}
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
				check()
				return r.result.Released || mode == "stop during payload" && seen[1]
			})
			if mode == "stop during payload" {
				target := check()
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
					if err := sibling.Return(); err != nil {
						t.Fatal(err)
					}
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
				if seen != [3]bool{true, true, true} || r.result.Err != nil || r.result.Written != committed {
					t.Fatalf("observed slices %v, result %+v", seen, r.result)
				}
			}
			if check() != 0 || !seen[0] || !seen[1] {
				t.Fatal("missing header, payload or terminal route removal")
			}
			// The first record contributed the two bytes 01 78.
			want := append([]byte{1, 'x'}, header...)
			want = append(want, payload[:r.result.Written]...)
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
