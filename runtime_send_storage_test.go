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

func TestRuntimeSendSharesOneContext(t *testing.T) {
	b := newInternalTestBackend(t)
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pair[0].Close()
		_ = pair[1].Close()
	})
	first, peer := Conn(pair[0].FD().Raw()), Conn(pair[1].FD().Raw())
	h := new(runtimeSendHandler)
	rt := withTestSendStorage(&Runtime{ctx: t.Context(), backend: b, ring: b.ring, handler: h,
		connBufs: map[Conn][]byte{first: nil, peer: nil}})
	if err := rt.Send(first, []byte("a")); err != nil {
		t.Fatal(err)
	}
	// Only the first target's context can become available to either peer.
	holdSpareContexts(t, b)
	t.Cleanup(holdWriterContext(t, rt))
	if err := rt.Send(peer, []byte("bb")); err != ErrWouldBlock {
		t.Fatalf("peer send = %v", err)
	}
	if err := rt.Send(first, []byte("ccc")); err != nil {
		t.Fatal(err)
	}
	pollNativeUntil(t, rt, func() bool { return len(h.written) == 3 || len(h.errors) != 0 })
	if !slices.Equal(h.written, []int{1, 2, 3}) || len(h.errors) != 0 || rt.routes.Len() != 0 {
		t.Fatalf("writes = %v, errors = %v, routes = %d", h.written, h.errors, rt.routes.Len())
	}
}

func TestRawReplyBeforeReadRearm(t *testing.T) {
	h := new(runtimeSendHandler)
	rt := newInternalTestRuntime(t, h)
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	conn, peer := Conn(pair[0].FD().Raw()), Conn(pair[1].FD().Raw())
	rt.openConn(conn)
	rt.openConn(peer)
	if err := rt.startRecv(conn, rt.sends[conn]); err != nil {
		t.Fatal(err)
	}
	// Post the request on the writer reserve. Withhold its terminal
	// delivery so only the read's ordinary context can serve the reply.
	holdSpareContexts(t, rt.backend)
	if err := rt.Send(peer, []byte("q")); err != ErrWouldBlock || !rt.flushPendingWork(t.Context()) {
		t.Fatalf("queued request = %v", err)
	}
	if err := rt.Send(conn, []byte("r")); err != ErrWouldBlock {
		t.Fatalf("queued reply = %v", err)
	}
	for _, event := range collectControlCQEs(t, rt.backend, 2) {
		if event.Ext == &rt.writeSQE {
			defer rt.handleExtCQE(t.Context(), &event)
		} else {
			rt.handleExtCQE(t.Context(), &event)
		}
	}
	// The peer sends nothing further until it gets the reply.
	pollNativeUntil(t, rt, func() bool {
		return len(h.errors) != 0 || len(h.written) != 0 && rt.sends[conn].isReading()
	})
	if len(h.errors) != 0 || !slices.Equal(h.written, []int{1}) || rt.pending != ([rawDirections]retryQueue{}) {
		t.Fatalf("errors %v, writes %v, pending %+v", h.errors, h.written, rt.pending)
	}
	var buf [1]byte
	if n, err := pair[1].Read(buf[:]); n != 1 || err != nil || buf[0] != 'r' {
		t.Fatalf("peer read = %q (%d, %v)", buf, n, err)
	}
}

func TestRawSendReserve(t *testing.T) {
	for _, name := range []string{"quiet read", "ordinary context returned"} {
		t.Run(name, func(t *testing.T) {
			h := new(runtimeSendHandler)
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
			// The read stays silent. Fill the remaining SQ entries with
			// identified NOPs and withhold their contexts after reap.
			count := rt.ring.SQAvailable()
			for range count {
				if _, err := submitBackendOpConcrete(rt.backend, NopOp{}); err != nil {
					t.Fatal(err)
				}
			}
			holdSpareContexts(t, rt.backend)
			if err := rt.Send(conn, []byte("x")); err != ErrWouldBlock {
				t.Fatalf("initial Send = %v", err)
			}
			if rt.flushPendingWork(t.Context()) || loadToken(&rt.writeSQE) != 0 || rt.pending[rawSend].count != 1 {
				t.Fatal("SQ refusal consumed the reserve or the waiting turn")
			}
			var spare *uring.ExtSQE
			for _, done := range collectControlCQEs(t, rt.backend, count) {
				if spare == nil && name == "ordinary context returned" {
					spare = done.Ext
					rt.ring.PutExtSQE(spare)
				} else {
					t.Cleanup(func() { rt.ring.PutExtSQE(done.Ext) })
				}
			}
			if !rt.flushPendingWork(t.Context()) || loadToken(&rt.writeSQE) == 0 {
				t.Fatal("retry did not take its private context first")
			}
			if spare != nil {
				takeRecycled(t, rt.backend, spare)
			}
			pollNativeUntil(t, rt, func() bool { return len(h.errors) != 0 || len(h.written) != 0 })
			if len(h.errors) != 0 || !slices.Equal(h.written, []int{1}) || !rt.sends[conn].isReading() ||
				rt.routes.Len() != 1 || loadToken(&rt.writeSQE) != 0 {
				t.Fatalf("errors %v, writes %v, routes %d", h.errors, h.written, rt.routes.Len())
			}
			takeRecycled(t, rt.backend)
			var got [1]byte
			if n, err := pair[1].Read(got[:]); err != nil || n != 1 || got[0] != 'x' {
				t.Fatalf("read %q (%d, %v)", got, n, err)
			}
		})
	}
}

func TestRawSendReserveCancellation(t *testing.T) {
	for _, order := range []string{"target first", "control first"} {
		t.Run(order, func(t *testing.T) {
			h := new(runtimeSendHandler)
			rt := newInternalTestRuntime(t, h)
			if err := rt.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			pair, err := sock.UnixSocketPair()
			if err != nil {
				t.Fatal(err)
			}
			holdSpareContexts(t, rt.backend)
			for i, payload := range []string{"a", "bb"} {
				conn := Conn(pair[i].FD().Raw())
				rt.openConn(conn)
				if err := rt.Send(conn, []byte(payload)); err != ErrWouldBlock {
					t.Fatalf("Send(%q) = %v", payload, err)
				}
			}
			if !rt.flushPendingWork(t.Context()) || rt.pending[rawSend].count != 1 {
				t.Fatal("expected just the first writer to post")
			}
			target := loadToken(&rt.writeSQE)
			send := collectControlCQEs(t, rt.backend, 1)[target]
			route, ok := rt.routes.Load(target)
			if !ok || send.Ext != &rt.writeSQE || send.Res != 1 {
				t.Fatal("missing first write")
			}
			// The kernel has finished the write, but the owner can still
			// name it in a cancellation before observing the result.
			if posted, err := rt.requestCancel(target, route); !posted || err != nil {
				t.Fatalf("cancel = %t, %v", posted, err)
			}
			control := collectControlCQEs(t, rt.backend, 1)[loadToken(&rt.cancelSQE)]
			if control.Ext != &rt.cancelSQE {
				t.Fatal("cancel did not use its own context")
			}
			first, last := &send, &control
			if order == "control first" {
				first, last = last, first
			}
			rt.handleExtCQE(t.Context(), first)
			if loadToken(&rt.writeSQE) != target || rt.flushPendingWork(t.Context()) {
				t.Fatal("writer identity reused while still named")
			}
			rt.handleExtCQE(t.Context(), last)
			if loadToken(&rt.writeSQE) != 0 || loadToken(&rt.cancelSQE) != 0 || rt.routes.Len() != 0 {
				t.Fatal("the last completion did not release both identities")
			}
			takeRecycled(t, rt.backend)
			if !rt.flushPendingWork(t.Context()) || loadToken(&rt.writeSQE) != target {
				t.Fatal("successor did not reuse the released writer context")
			}
			pollNativeUntil(t, rt, func() bool { return len(h.errors) != 0 || len(h.written) == 2 })
			if len(h.errors) != 0 || !slices.Equal(h.written, []int{1, 2}) || rt.routes.Len() != 0 {
				t.Fatalf("errors %v, writes %v, routes %d", h.errors, h.written, rt.routes.Len())
			}
			takeRecycled(t, rt.backend)
		})
	}
}

func TestRawReceiveTurns(t *testing.T) {
	ctx := t.Context()
	rt := withTestSendStorage(&Runtime{ctx: ctx, handler: NoopHandler{}, backend: &Backend{},
		connBufs: map[Conn][]byte{0: {0}, 1: {1}, 2: {2}},
		closing:  make(map[Conn]struct{})})
	rt.sends[0].receiving = inputInFlight
	var attempts []Conn
	free := 0
	reserve := func(c Conn) error {
		attempts = append(attempts, c)
		if free == 0 {
			return ErrWouldBlock
		}
		free--
		return nil
	}
	rt.sendStarter = func(c Conn) error { return reserve(-c) } // Negative entries denote writes.
	rt.recvStarter = func(c Conn) error {
		if err := reserve(c); err != nil {
			return err
		}
		rt.sends[c].receiving = inputInFlight
		return nil
	}
	for _, c := range []Conn{1, 2} {
		rt.handleRecvArmError(ctx, c, rt.startRecv(c, rt.sends[c]))
	}
	if err := rt.Send(1, []byte("x")); err != ErrWouldBlock {
		t.Fatalf("Send = %v", err)
	}
	if err := rt.Poll(); err != ErrWouldBlock || !slices.Equal(attempts, []Conn{1, -1, -1}) {
		t.Fatalf("blocked pass = %v, attempts %v", err, attempts)
	}
	// One returning read and one more free context. The write gets the
	// first, then the oldest read can post without waiting for its return.
	free, attempts = 2, nil
	rt.onRecv(ctx, &uring.CQEView{Res: 1}, 0)
	if len(attempts) != 0 || !rt.sends[1].waiting[rawSend] || !rt.sends[1].waiting[rawRecv] {
		t.Fatalf("early rearm, attempts %v, pending %+v", attempts, rt.pending)
	}
	if err := rt.Poll(); err != nil || !slices.Equal(attempts, []Conn{-1, 1, 2}) || !rt.sends[1].isReading() ||
		rt.pending[rawSend].count != 0 || rt.pending[rawRecv].count != 2 {
		t.Fatalf("spare capacity = %v, attempts %v, pending %+v", err, attempts, rt.pending)
	}
	// A hot reader returns behind both earlier waiters.
	free, attempts = 1, nil
	rt.onRecv(ctx, &uring.CQEView{Res: 1}, 1)
	if err := rt.Poll(); err != nil || !slices.Equal(attempts, []Conn{2, 0}) || !rt.sends[2].isReading() ||
		rt.pending[rawRecv] != (retryQueue{first: 0, last: 1, count: 2}) {
		t.Fatalf("rearm = %v, attempts %v, remaining %+v", err, attempts, rt.pending[rawRecv])
	}
}

func TestRawReceiveRetryReusesDescriptor(t *testing.T) {
	ctx := t.Context()
	h := new(ServeMux)
	rt := withTestSendStorage(&Runtime{ctx: ctx, handler: h, backend: &Backend{},
		connBufs: map[Conn][]byte{0: nil, 1: nil}, closing: make(map[Conn]struct{})})
	rt.closeStarter = func(c Conn) error {
		delete(rt.closing, c)
		delete(rt.sends, c)
		return nil
	}
	for _, c := range []Conn{0, 1} {
		rt.handleRecvArmError(ctx, c, ErrWouldBlock)
	}
	old := rt.sends[0]
	var tries []Conn
	rt.recvStarter = func(c Conn) error {
		tries = append(tries, c)
		if rt.sends[c] == old {
			return uring.ErrClosed
		}
		return nil
	}
	h.OnError(func(_ context.Context, err error) {
		if err != uring.ErrClosed || old.waiting[rawRecv] {
			t.Fatalf("failure = %v, old membership %v", err, old.waiting)
		}
		if err := rt.Close(0); err != nil {
			t.Fatal(err)
		}
		rt.openConn(0)
		rt.handleRecvArmError(ctx, 0, rt.startRecv(0, rt.sends[0]))
	})
	if err := rt.Poll(); err != nil || !slices.Equal(tries, []Conn{0}) ||
		rt.pending[rawRecv] != (retryQueue{first: 1, last: 0, count: 2}) {
		t.Fatalf("failure pass = %v, attempts %v, remaining %+v", err, tries, rt.pending)
	}
	if err := rt.Poll(); err != nil || !slices.Equal(tries, []Conn{0, 1, 0}) || rt.pending[rawRecv].count != 0 {
		t.Fatalf("next pass = %v, attempts %v, remaining %+v", err, tries, rt.pending)
	}
}

func TestRuntimeSendTurn(t *testing.T) {
	const a, b, c Conn = 0, 1, 2
	for _, tc := range []struct {
		name   string
		result int32
		next   string
	}{
		{"short", 1, "yz"},
		{"retry", -int32(zcall.EAGAIN), "xyz"},
		{"successor", 3, "next"},
		{"callback", 3, "again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			h := new(ServeMux)
			rt := withTestSendStorage(&Runtime{ctx: ctx, handler: h, backend: &Backend{},
				opts:     RuntimeOptions{MaxPendingSends: 2, MaxPendingSendBytes: 8},
				connBufs: map[Conn][]byte{a: nil, b: nil, c: nil}})
			busy := false
			var tries, posts []Conn
			rt.sendStarter = func(conn Conn) error {
				tries = append(tries, conn)
				if busy {
					return ErrWouldBlock
				}
				busy = true
				posts = append(posts, conn)
				return nil
			}
			var written []int
			h.OnWritten(func(_ context.Context, conn Conn, n int) {
				written = append(written, n)
				if tc.name == "callback" && conn == a && n == 3 {
					if err := rt.Send(a, []byte(tc.next)); err != ErrWouldBlock {
						t.Fatalf("reentrant Send = %v", err)
					}
				}
			})
			if err := rt.Send(a, []byte("xyz")); err != nil {
				t.Fatal(err)
			}
			if err := rt.Send(b, []byte("b")); err != ErrWouldBlock {
				t.Fatalf("waiting Send = %v", err)
			}
			if tc.name == "successor" {
				if err := rt.Send(a, []byte(tc.next)); err != nil {
					t.Fatal(err)
				}
			}
			busy = false
			rt.onSend(ctx, &uring.CQEView{Res: tc.result}, int32(a))
			if err := rt.Send(c, []byte("cc")); err != ErrWouldBlock {
				t.Fatalf("fresh Send = %v", err)
			}
			if !slices.Equal(tries, []Conn{a, b}) || rt.pending[rawSend].count != 3 {
				t.Fatalf("bypassed waiter or joined twice, tries %v, queue %+v", tries, rt.pending[rawSend])
			}
			for i, conn := range []Conn{b, a, c} {
				if !rt.flushPendingWork(ctx) || len(posts) != i+2 || posts[i+1] != conn {
					t.Fatalf("turn %d posted %v", i, posts)
				}
				data := rt.sends[conn].remaining()
				if conn == a && string(data) != tc.next {
					t.Fatalf("resumed %q, want %q", data, tc.next)
				}
				busy = false
				rt.onSend(ctx, &uring.CQEView{Res: int32(len(data))}, int32(conn))
			}
			want := []int{1, 3, 2}
			if tc.result == 3 {
				want = []int{3, 1, len(tc.next), 2}
			}
			if !slices.Equal(written, want) || rt.pending[rawSend].count != 0 {
				t.Fatalf("writes %v, want %v, remaining %+v", written, want, rt.pending[rawSend])
			}
		})
	}
}

// Raw.Retry.order_iff checks a fixed order by observing just the last writer.
// Closing the next writer frees a turn. Closing the previous one cannot.
func TestSendRetryOrderFromOneWaiter(t *testing.T) {
	const waiter Conn = 9
	ahead := []Conn{5, 0, 3, 2, 1}
	for k := 1; k < len(ahead); k++ {
		for _, closeAt := range []int{k, k - 1} {
			slots := 0
			served := false
			rt := &Runtime{
				opts:     RuntimeOptions{MaxPendingSends: 1, MaxPendingSendBytes: 1},
				connBufs: make(map[Conn][]byte), closing: make(map[Conn]struct{}),
				sendStarter: func(c Conn) error {
					if slots == 0 {
						return ErrWouldBlock
					}
					slots--
					served = served || c == waiter
					return nil
				},
			}
			for _, c := range append(ahead, waiter) {
				rt.openConn(c)
				if err := rt.Send(c, []byte{1}); err != ErrWouldBlock {
					t.Fatalf("Send(%d) = %v", c, err)
				}
			}
			slots = k
			rt.flushPendingWork(t.Context())
			if slots != 0 || !rt.beginClose(ahead[closeAt]) {
				t.Fatalf("could not close writer %d after %d posts", ahead[closeAt], k)
			}
			slots = len(ahead) - k
			rt.flushPendingWork(t.Context())
			if slots != 0 || served != (closeAt == k) {
				t.Fatalf("closed writer %d after %d posts, waiter served = %t, slots left = %d", ahead[closeAt], k, served, slots)
			}
		}
	}
}

func TestSendRetryFailureCallback(t *testing.T) {
	h := new(reentrantSendHandler)
	rt := withTestSendStorage(&Runtime{ctx: t.Context(), backend: &Backend{}, handler: h,
		closing: make(map[Conn]struct{}), connBufs: map[Conn][]byte{0: nil, 1: nil, 2: nil, 3: nil},
		sendStarter: func(Conn) error { return ErrWouldBlock }})
	rt.closeStarter = func(c Conn) error {
		delete(rt.closing, c)
		delete(rt.sends, c)
		return nil
	}
	for _, c := range []Conn{0, 1, 2} {
		if err := rt.Send(c, []byte("x")); err != ErrWouldBlock {
			t.Fatalf("Send(%d) = %v", c, err)
		}
	}
	var attempts []Conn
	rt.sendStarter = func(c Conn) error {
		attempts = append(attempts, c)
		if c == 0 {
			return uring.ErrClosed
		}
		return nil
	}
	h.failed = func() {
		if rt.sends[0].waiting[rawSend] || rt.pending[rawSend].first != 1 {
			t.Fatal("failed writer still queued during callback")
		}
		if err := rt.Close(1); err != nil {
			t.Fatal(err)
		}
		if err := rt.Send(3, []byte("new")); err != ErrWouldBlock {
			t.Fatalf("callback Send = %v", err)
		}
	}
	if err := rt.Poll(); err != nil || !slices.Equal(attempts, []Conn{0}) || rt.pending[rawSend].count != 2 {
		t.Fatalf("failure pass = %v, attempts %v, remaining %+v", err, attempts, rt.pending[rawSend])
	}
	if err := rt.Poll(); err != nil || !slices.Equal(attempts, []Conn{0, 2, 3}) || rt.pending[rawSend].count != 0 {
		t.Fatalf("next pass = %v, attempts %v, remaining %+v", err, attempts, rt.pending[rawSend])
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

func TestSendRetryPressure(t *testing.T) {
	const peers = 32
	ctx := t.Context()
	probes, reads := 0, 0
	var result error
	rt := &Runtime{ctx: ctx, backend: &Backend{}, handler: NoopHandler{},
		opts:        RuntimeOptions{MaxPendingSends: 1, MaxPendingSendBytes: 1},
		connBufs:    make(map[Conn][]byte, peers),
		recvStarter: func(Conn) error { reads++; return result },
		sendStarter: func(Conn) error {
			probes++
			return result
		},
	}
	for i := range peers {
		rt.openConn(Conn(i))
	}
	payload := []byte{1}
	done := uring.CQEView{Res: 1}
	cycle := func() {
		probes, reads, result = 0, 0, ErrWouldBlock
		for i := range peers {
			if err := rt.Send(Conn(i), payload); err != ErrWouldBlock {
				t.Fatalf("Send(%d) = %v", i, err)
			}
		}
		for i := range peers {
			c := Conn(i)
			rt.handleRecvArmError(ctx, c, rt.startRecv(c, rt.sends[c]))
		}
		if err := rt.Poll(); err != ErrWouldBlock || probes != 2 || reads != 0 || rt.pending[rawSend].count != peers || rt.pending[rawRecv].count != peers {
			t.Fatalf("blocked Poll = %v, writes %d, reads %d, queued %+v", err, probes, reads, rt.pending)
		}
		result = nil
		if !rt.flushPendingWork(ctx) || probes != peers+2 || reads != peers || rt.pending != ([rawDirections]retryQueue{}) {
			t.Fatal("failed to post every waiting head once")
		}
		for i := range peers {
			rt.onSend(ctx, &done, int32(i))
		}
	}
	if n := FirstUseAllocs(cycle); n != 0 {
		t.Fatalf("first retry cycle allocated %v", n)
	}
	if n := testing.AllocsPerRun(100, cycle); n != 0 {
		t.Fatalf("reused retry cycle allocated %v", n)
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
