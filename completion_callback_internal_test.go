// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex

import (
	"context"
	"testing"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

func TestReceiveContextDuringCallback(t *testing.T) {
	for _, order := range []string{"unpaired", "target first", "control first"} {
		t.Run(order, func(t *testing.T) {
			h := new(ServeMux)
			rt := newInternalTestRuntime(t, h)
			if err := rt.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			pair, err := sock.UnixSocketPair()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pair[1].Close() })
			conn := Conn(pair[0].FD().Raw())
			rt.openConn(conn)
			if err := rt.startRecv(conn, rt.sends[conn]); err != nil {
				t.Fatal(err)
			}
			var target, control takt.Token
			rt.routes.ForEach(func(token takt.Token, route runtimeCompletionRoute) bool {
				if route.kind == runtimeRouteRecv && route.fd == int32(conn) {
					target = token
				}
				return true
			})
			if target == 0 {
				t.Fatal("missing receive route")
			}

			var received, written int
			h.OnData(func(_ context.Context, c Conn, data []byte) {
				received++
				if order == "target first" {
					r, live := rt.routes.Load(control)
					if !live || r.retiredTarget == nil || loadToken(r.retiredTarget) != target {
						t.Error("live cancel did not hold the completed target at callback entry")
					}
				}
				err := rt.Send(c, []byte{'r'})
				replacement, live := rt.routes.Load(target)
				reused := live && replacement.kind == runtimeRouteSend && replacement.fd == int32(c)
				wantReuse := order != "target first"
				if (wantReuse && err != nil) || (!wantReuse && err != ErrWouldBlock) || reused != wantReuse {
					t.Errorf("callback Send = %v, send reused receive context = %t, want reuse = %t", err, reused, wantReuse)
				}
				if c != conn || string(data) != "q" {
					t.Errorf("callback borrow after Send = %q on %d", data, c)
				}
			})
			h.OnWritten(func(_ context.Context, c Conn, n int) {
				if c != conn || n != 1 {
					t.Errorf("unexpected write completion on %d for %d bytes", c, n)
				}
				written++
			})
			if n, err := pair[1].Write([]byte{'q'}); n != 1 || err != nil {
				t.Fatalf("peer write = %d, %v", n, err)
			}
			if order == "unpaired" {
				holdSpareContexts(t, rt.backend)
				pollNativeUntil(t, rt, func() bool { return received > 0 })
			} else {
				// The host has finished the read. The owner still has its route
				// and can submit a cancel before observing either terminal result.
				read := collectControlCQEs(t, rt.backend, 1)[target]
				route, ok := rt.routes.Load(target)
				if read.Ext == nil || read.Res != 1 || !ok {
					t.Fatal("expected the identified positive receive")
				}
				if accepted, err := rt.requestCancel(target, route); !accepted || err != nil {
					t.Fatalf("cancel = %t, %v", accepted, err)
				}
				route, _ = rt.routes.Load(target)
				control = route.cancelPeer
				cancel := collectControlCQEs(t, rt.backend, 1)[control]
				if cancel.Ext == nil {
					t.Fatal("missing cancel completion")
				}
				// Select delivery order after reaping real CQEs. Model the same
				// dispatch guard as Poll while delivering this controlled batch.
				deliver := func(cqe *uring.ExtCQE) {
					rt.dispatchActive = true
					rt.handleExtCQE(t.Context(), cqe)
					if err := rt.finishPoll(nil); err != nil {
						t.Fatal(err)
					}
				}
				if order == "control first" {
					deliver(&cancel)
				}
				holdSpareContexts(t, rt.backend)
				deliver(&read)
				if order == "target first" {
					deliver(&cancel)
				}
			}
			pollNativeUntil(t, rt, func() bool { return written > 0 })
			var reply [2]byte
			n, err := pair[1].Read(reply[:])
			if n != 1 || err != nil || reply[0] != 'r' || received != 1 || written != 1 {
				t.Fatalf("peer read = %q (%d, %v), data callbacks = %d, writes = %d", reply, n, err, received, written)
			}
		})
	}
}
