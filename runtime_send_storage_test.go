// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"slices"
	"testing"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

type reentrantSendHandler struct {
	NoopHandler
	written func()
	failed  func()
}

func (h *reentrantSendHandler) HandleWritten(context.Context, Conn, int) { h.written() }
func (h *reentrantSendHandler) HandleError(context.Context, error) {
	if h.failed != nil {
		h.failed()
	}
}

func TestRuntimeCopiedCompletionSurvivesSiblingReuse(t *testing.T) {
	b := newInternalTestBackend(t)
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pair[0].Close()
		_ = pair[1].Close()
	})
	first, sibling := Conn(pair[0].FD().Raw()), Conn(pair[1].FD().Raw())
	mux := &ServeMux{}
	rt := withTestSendStorage(&Runtime{backend: b, ring: b.ring, handler: mux,
		connBufs: map[Conn][]byte{first: nil, sibling: nil}})
	if err := rt.Send(first, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := rt.Send(sibling, []byte("bb")); err != nil {
		t.Fatal(err)
	}
	// Both replies have left the CQ. Deliver the second borrow first,
	// independently of kernel completion order.
	events := collectControlCQEs(t, b, 2)
	tokens := make(map[Conn]takt.Token)
	for token := range events {
		route, ok := rt.routes.Load(token)
		if !ok || route.kind != runtimeRouteSend {
			t.Fatal("copied completion has no send route")
		}
		tokens[Conn(route.fd)] = token
	}
	pending, retiring := events[tokens[first]], events[tokens[sibling]]
	if pending.Ext == nil || retiring.Ext == nil || pending.Ext == retiring.Ext {
		t.Fatal("expected two distinct submitted contexts")
	}
	holdSpareContexts(t, b)
	type written struct {
		conn Conn
		n    int
	}
	var calls []written
	mux.OnWritten(func(_ context.Context, conn Conn, n int) {
		calls = append(calls, written{conn, n})
		if len(calls) == 1 {
			if loadToken(pending.Ext) != tokens[first] {
				t.Fatal("returning the sibling cleared the pending completion's token")
			}
			refused := &captureBackendOp{err: uring.ErrInvalidParam}
			if tok, err := b.Submit(refused); err != refused.err || tok != 0 || refused.ext != retiring.Ext {
				t.Fatal("refused submission did not borrow and return the sibling context")
			}
			if err := rt.Send(sibling, []byte("ccc")); err != nil {
				t.Fatal(err)
			}
		}
	})
	rt.handleExtCQE(t.Context(), &retiring)
	reused, ok := collectControlCQEs(t, b, 1)[tokens[sibling]]
	if !ok || reused.Ext != retiring.Ext {
		t.Fatal("callback send did not reuse the returned sibling context")
	}
	rt.handleExtCQE(t.Context(), &pending)
	rt.handleExtCQE(t.Context(), &reused)
	if want := []written{{sibling, 2}, {first, 1}, {sibling, 3}}; !slices.Equal(calls, want) {
		t.Fatalf("written callbacks = %v, want %v", calls, want)
	}
}

func TestRuntimeSendReentrantCompletionRetainsSuccessor(t *testing.T) {
	for _, closeNext := range []bool{false, true} {
		t.Run(map[bool]string{false: "send", true: "send-then-close"}[closeNext], func(t *testing.T) {
			const conn = Conn(-1)
			h := &reentrantSendHandler{}
			rt := withTestSendStorage(&Runtime{
				handler:  h,
				opts:     RuntimeOptions{MaxPendingSends: 1, MaxPendingSendBytes: 8},
				connBufs: map[Conn][]byte{conn: nil}, closing: make(map[Conn]struct{}),
			})
			var submitted takt.Token
			rt.sendStarter = func(Conn) error {
				submitted++
				rt.rememberRoute(submitted, runtimeRouteSend, int32(conn))
				return nil
			}
			rt.cancelStarter = func(takt.Token) (takt.Token, error) { return 3, nil }
			owner := &EffHandler{}
			first, err, _ := rt.send(conn, []byte("first"), owner)
			if err != nil {
				t.Fatal(err)
			}
			var second sendReceipt
			h.written = func() {
				if rt.writtenCompletion != (effectWrite{handler: owner, receipt: first, admission: rt.sends[conn], written: 5}) {
					t.Fatal("retirement changed the completing write")
				}
				second, err, _ = rt.send(conn, []byte("second"), owner)
				if err != nil {
					t.Fatal(err)
				}
				if closeNext {
					if err := rt.Close(conn); err != nil {
						t.Fatal(err)
					}
				}
			}
			ext := new(uring.ExtSQE)
			storeToken(ext, 1)
			rt.handleExtCQE(context.Background(), &uring.ExtCQE{Ext: ext, Res: 5})
			state := rt.sends[conn]
			if submitted != 2 || second == first || state == nil || state.items == 0 || state.records[state.head].receipt != second || string(state.remaining()) != "second" {
				t.Fatal("reentrant successor was lost, submitted twice, or aliased its receipt")
			}
			if !RuntimeWorldValid(rt.snapshotWorld()) {
				t.Fatal("invalid successor world")
			}
			if closeNext {
				storeToken(ext, 2)
				rt.handleExtCQE(context.Background(), &uring.ExtCQE{Ext: ext, Res: -int32(zcall.ECANCELED)})
				if rt.sends[conn] != nil {
					t.Fatal("terminal target retained closed send storage")
				}
			}
		})
	}
}

func TestRuntimeSendErrorCallbackKeepsAdmissionInvariant(t *testing.T) {
	const conn = Conn(-1)
	h := &reentrantSendHandler{}
	rt := withTestSendStorage(&Runtime{
		handler: h, connBufs: map[Conn][]byte{conn: nil}, closing: make(map[Conn]struct{}),
	})
	rt.sends[conn].enqueue([]byte("failed"), nil, 0)
	rt.sendStarter = func(Conn) error {
		rt.rememberRoute(2, runtimeRouteSend, int32(conn))
		return nil
	}
	rt.cancelStarter = func(takt.Token) (takt.Token, error) { return 3, nil }
	h.failed = func() {
		if err := rt.Send(conn, []byte("callback")); err != nil {
			t.Fatal(err)
		}
	}
	rt.onSend(context.Background(), &uring.CQEView{Res: -int32(zcall.EPIPE)}, int32(conn))
	if !rt.isClosing(conn) || rt.sends[conn] == nil || string(rt.sends[conn].remaining()) != "callback" {
		t.Fatal("error callback lost admitted successor storage before its target CQE")
	}
}

func TestRuntimeSendWrapDeliversOneWrittenEvent(t *testing.T) {
	const conn = Conn(-1)
	h := &runtimeSendHandler{}
	rt := withTestSendStorage(&Runtime{
		handler: h, opts: RuntimeOptions{MaxPendingSends: 3, MaxPendingSendBytes: 8},
		connBufs: map[Conn][]byte{conn: nil}, closing: make(map[Conn]struct{}),
	})
	var submitted []string
	rt.sendStarter = func(Conn) error {
		submitted = append(submitted, string(rt.sends[conn].remaining()))
		return nil
	}
	for _, data := range []string{"abcd", "ef"} {
		if err := rt.Send(conn, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	rt.onSend(context.Background(), &uring.CQEView{Res: 4}, int32(conn))
	if err := rt.Send(conn, []byte("WXYZ")); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		rt.onSend(context.Background(), &uring.CQEView{Res: 2}, int32(conn))
	}
	if !slices.Equal(submitted, []string{"abcd", "ef", "WX", "YZ"}) || !slices.Equal(h.written, []int{4, 2, 4}) {
		t.Fatalf("submissions=%q written=%v", submitted, h.written)
	}
}

func TestRuntimeEchoDoesNotAllocateAfterAdmission(t *testing.T) {
	h := newRuntimeEchoHarness(t)
	allocs := testing.AllocsPerRun(1000, func() {
		if err := h.roundTrip(); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("real-ring echo allocations = %g, want 0", allocs)
	}
}

func TestComposedRuntimeEchoDoesNotAllocateAfterAdmission(t *testing.T) {
	h := newRuntimeEchoHarness(t)
	mux := new(ServeMux)
	mux.Handle(h)
	h.rt.handler = CombineHandlers(mux, NoopHandler{})
	bindRuntimeGraph(h.rt.handler, h.rt)
	allocs := testing.AllocsPerRun(1000, func() {
		if err := h.roundTrip(); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("composed real-ring echo allocations = %g, want 0", allocs)
	}
}

type recyclingConnHandler struct {
	NoopHandler
	recycle func()
}

func (h *recyclingConnHandler) HandleAccept(context.Context, Conn, Listener) { h.recycle() }
func (h *recyclingConnHandler) HandleConnect(context.Context, Conn)          { h.recycle() }
func (h *recyclingConnHandler) HandleData(context.Context, Conn, []byte)     { h.recycle() }
func (h *recyclingConnHandler) HandleError(context.Context, error)           { h.recycle() }

func TestRuntimeCallbackCannotActOnReusedConnection(t *testing.T) {
	const conn = Conn(77)
	ctx := context.Background()
	cases := []struct {
		name string
		run  func(*Runtime)
	}{
		{"accept", func(rt *Runtime) {
			rt.onAccept(ctx, &uring.CQEView{Res: int32(conn), Flags: uring.IORING_CQE_F_MORE}, -1)
		}},
		{"connect", func(rt *Runtime) { rt.onConnect(ctx, &uring.CQEView{}, int32(conn)) }},
		{"receive", func(rt *Runtime) { rt.onRecv(ctx, &uring.CQEView{Res: 1}, int32(conn)) }},
		{"receive-error", func(rt *Runtime) { rt.onRecv(ctx, &uring.CQEView{Res: -int32(zcall.EPIPE)}, int32(conn)) }},
		{"send-error", func(rt *Runtime) { rt.failSend(ctx, conn, zcall.Errno(zcall.EPIPE)) }},
		{"connect-error", func(rt *Runtime) { rt.failConnect(ctx, conn, zcall.Errno(zcall.EPIPE)) }},
		{"receive-arm-error", func(rt *Runtime) { rt.handleRecvArmError(ctx, conn, zcall.Errno(zcall.EPIPE)) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &recyclingConnHandler{}
			rt := withTestSendStorage(&Runtime{
				handler: h, opts: RuntimeOptions{MaxPendingSends: 1, MaxPendingSendBytes: 8},
				connBufs: map[Conn][]byte{conn: {1}}, closing: make(map[Conn]struct{}),
			})
			arms, closes := 0, 0
			rt.recvStarter = func(Conn) error { arms++; return nil }
			// Model descriptor retirement without closing an unowned real fd.
			rt.closeStarter = func(c Conn) error {
				closes++
				delete(rt.closing, c)
				delete(rt.sends, c)
				return nil
			}
			var replacement *connSendState
			h.recycle = func() {
				if err := rt.Close(conn); err != nil {
					t.Fatal(err)
				}
				rt.openConn(conn)
				replacement = rt.sends[conn]
			}
			tc.run(rt)
			if replacement == nil || rt.sends[conn] != replacement || closes != 1 || arms != 0 {
				t.Fatalf("callback acted on replacement: closes=%d receive arms=%d", closes, arms)
			}
			if _, open := rt.connBufs[conn]; !open {
				t.Fatal("replacement connection was retired")
			}
		})
	}
}
