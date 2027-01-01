// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"testing"

	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/cove/step"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func exhaustExtSQEs(t *testing.T, rt *Runtime) {
	t.Helper()

	var borrowed []*uring.ExtSQE
	for {
		ext := rt.Ring().ExtSQE()
		if ext == nil {
			break
		}
		borrowed = append(borrowed, ext)
	}
	t.Cleanup(func() {
		for _, ext := range borrowed {
			rt.Ring().PutExtSQE(ext)
		}
	})
	if len(borrowed) == 0 {
		t.Skip("extended SQE pool was already exhausted")
	}
}

func TestEffHandlerSendWouldBlockArmsWrittenWait(t *testing.T) {
	rt, err := NewRuntime(NoopHandler{}, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	exhaustExtSQEs(t, rt)

	const conn = Conn(321)
	rt.openConn(conn)
	rt.connBufs[conn] = make([]byte, 1)
	h := NewEffHandler(rt, func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
		return SendThen(conn, []byte("payload"), kont.Pure[struct{}](struct{}{}))
	})

	h.HandleAccept(context.Background(), conn, 7)

	cc := h.conns[conn]
	if !waitingFor[SendDataOp](cc) {
		t.Fatalf("wait state = %#v, want write", cc)
	}
	if !rt.sends[conn].waiting[rawSend] {
		t.Fatal("send backpressure should leave conn pending for resubmit")
	}
	if _, ok := rt.closing[conn]; ok {
		t.Fatal("send backpressure should not close the connection")
	}
}

func newEffSuspensionView(t *testing.T, conn Conn, listener Listener, eff kont.Eff[struct{}]) ConnSuspensionView {
	t.Helper()

	_, sv := step.StartExpr(NewConnContext(conn, listener), kont.Reify(eff))
	if sv.Completed() {
		t.Fatal("expected initial suspension")
	}
	return sv
}

func TestEffHandlerWrittenCompletionAdvancesToRecvWait(t *testing.T) {
	const conn = Conn(322)
	h := NewEffHandler(nil, nil)
	cc := &connCont{
		sv: newEffSuspensionView(t, conn, 7, SendThen(conn, []byte("payload"), RecvBind(conn, func([]byte) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		}))),
	}
	h.conns[conn] = cc
	before := cc.sv.Ctx

	h.HandleWritten(context.Background(), conn, len("payload"))

	cc = h.conns[conn]
	if !waitingFor[RecvDataOp](cc) || cc.sv.Ask().Conn != conn {
		t.Fatalf("advanced wait state = %#v, want receive on conn %d", cc, conn)
	}
	after := cc.sv.Ctx
	if !after.LastDataAt.Equal(before.LastDataAt) {
		t.Fatalf("LastDataAt changed on control completion: got %v, want %v", after.LastDataAt, before.LastDataAt)
	}
	if after.Conn != before.Conn || after.Listener != before.Listener || !after.AcceptedAt.Equal(before.AcceptedAt) {
		t.Fatalf("ConnContext changed on control completion: got %#v, want %#v", after, before)
	}
}

func TestEffHandlerWrittenTerminalCompletionClearsContinuation(t *testing.T) {
	const conn = Conn(323)
	h := NewEffHandler(nil, nil)
	cc := &connCont{
		sv: newEffSuspensionView(t, conn, 7, SendThen(conn, []byte("payload"), kont.Pure[struct{}](struct{}{}))),
	}
	h.conns[conn] = cc

	h.HandleWritten(context.Background(), conn, len("payload"))

	if _, ok := h.conns[conn]; ok {
		t.Fatal("terminal written resume should clear the active continuation")
	}
	if cc.sv.Suspension != nil {
		t.Fatal("terminal written resume should clear the stored suspension")
	}
}

func TestEffHandlerAcceptGuardRejectsAndReports(t *testing.T) {
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
	})
	h := NewEffHandler(rt, func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
		return RecvBind(conn, func([]byte) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		})
	}, WithEffGuardExpr(expr.False[ConnContext]()))

	const conn = Conn(324)
	rt.openConn(conn)
	rt.closeStarter = func(Conn) error { return nil }
	h.HandleAccept(context.Background(), conn, 7)

	if _, ok := h.conns[conn]; ok {
		t.Fatal("guard-rejected accept should not track an active continuation")
	}
	if len(rec.errors) != 1 {
		t.Fatalf("errors = %v, want one guard violation", rec.errors)
	}
	gv, ok := rec.errors[0].(*GuardViolation)
	if !ok || gv.Conn != conn || gv.Failed != "eff accept guard" {
		t.Fatalf("guard error = %#v, want eff accept guard for conn %d", rec.errors[0], conn)
	}
}

func TestEffHandlerSendRuntimeErrorAbortsContinuation(t *testing.T) {
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
		sends:    make(map[Conn]*connSendState),
	})
	h := NewEffHandler(rt, func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
		return SendThen(conn, []byte("payload"), kont.Pure[struct{}](struct{}{}))
	})

	const conn = Conn(325)
	rt.openConn(conn)
	rt.sendStarter = func(Conn) error { return ErrClosed }
	rt.closeStarter = func(Conn) error { return nil }
	h.HandleAccept(context.Background(), conn, 7)

	if len(h.conns) != 0 {
		t.Fatalf("active continuations = %d, want 0 after terminal send error", len(h.conns))
	}
	if len(rec.errors) != 1 || !errors.Is(rec.errors[0], ErrClosed) {
		t.Fatalf("errors = %v, want ErrClosed", rec.errors)
	}
}

func TestEffHandlerRejectsConnectionAffinityViolations(t *testing.T) {
	t.Parallel()

	const (
		ambient = Conn(401)
		foreign = Conn(402)
	)
	tests := []struct {
		name string
		eff  kont.Eff[struct{}]
	}{
		{
			name: "send",
			eff:  SendThen(foreign, []byte("x"), kont.Pure(struct{}{})),
		},
		{
			name: "recv",
			eff: kont.Then[kont.Resumed, []byte, struct{}](
				PerformRecv(foreign),
				kont.Pure(struct{}{}),
			),
		},
		{
			name: "close",
			eff:  CloseThen(foreign, kont.Pure(struct{}{})),
		},
		{
			name: "throw protocol",
			eff:  ThrowProtocol(foreign, ErrClosed),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &sessionErrorRecorder{}
			rt := withTestSendStorage(&Runtime{
				handler:  rec,
				connBufs: map[Conn][]byte{ambient: nil, foreign: nil},
				closing:  make(map[Conn]struct{}),
				sends:    make(map[Conn]*connSendState),
				closeStarter: func(Conn) error {
					return nil
				},
			})
			h := NewEffHandler(rt, nil)
			cc := &connCont{sv: newEffSuspensionView(t, ambient, 7, tc.eff), admission: connAdmission(rt, ambient)}

			h.stepEffects(context.Background(), cc)

			if cc.sv.Suspension != nil || len(h.conns) != 0 {
				t.Fatal("affinity violation retained the suspended continuation")
			}
			if len(rec.errors) != 1 || !errors.Is(rec.errors[0], ErrConnectionAffinity) {
				t.Fatalf("errors = %v, want ErrConnectionAffinity", rec.errors)
			}
			if _, ok := rt.closing[ambient]; !ok {
				t.Fatal("affinity violation did not close the ambient connection")
			}
			if _, ok := rt.closing[foreign]; ok {
				t.Fatal("affinity violation closed the foreign connection")
			}
		})
	}
}

type acceptSendHandler struct {
	NoopHandler
	rt   *Runtime
	data []byte
	err  error
}

func (h *acceptSendHandler) HandleAccept(_ context.Context, conn Conn, _ Listener) {
	h.err = h.rt.Send(conn, h.data)
}

func TestSharedEffectAcceptPreservesReceipt(t *testing.T) {
	const conn = Conn(0)
	for _, kind := range []string{"handler", "middleware"} {
		t.Run(kind, func(t *testing.T) {
			starts, resumes := 0, 0
			protocol := func(c Conn, _ *Runtime) kont.Eff[struct{}] {
				starts++
				return kont.Bind(PerformSend(c, []byte("x")), func(int) kont.Eff[struct{}] {
					resumes++
					return RecvBind(c, func([]byte) kont.Eff[struct{}] {
						return kont.Pure(struct{}{})
					})
				})
			}
			var h Handler
			var downstream CountingHandler
			if kind == "middleware" {
				h = EffMiddleware(nil, protocol)(&downstream)
			} else {
				h = NewEffHandler(nil, protocol)
			}
			mux := new(ServeMux)
			root := CombineHandlers(h, mux)
			rt := newDispatchRuntimeForTest(root, conn)
			rt.sendStarter = func(Conn) error { return nil }
			mux.Handle(h)

			ctx := context.Background()
			root.HandleAccept(ctx, conn, 7)
			state := rt.sends[conn]
			if starts != 1 || state.items != 1 || state.records[state.head].receipt == 0 {
				t.Fatalf("starts=%d sends=%d, want one receipt-bearing send", starts, state.items)
			}
			if kind == "middleware" && downstream.Accepted != 2 {
				t.Fatalf("forwarded accepts=%d, want both visits", downstream.Accepted)
			}
			rt.onSend(ctx, &uring.CQEView{Res: 1}, int32(conn))
			if resumes != 1 || state.items != 0 {
				t.Fatalf("resumes=%d sends=%d after completion", resumes, state.items)
			}
		})
	}
}

func TestEffectWrittenSuppressionDischargesWait(t *testing.T) {
	const conn = Conn(0)
	ctx := context.Background()
	resumed := false
	h := NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return kont.Bind(PerformSend(c, []byte("abc")), func(int) kont.Eff[struct{}] {
			resumed = true
			return PerformClose(c)
		})
	})
	var delivered int
	drop := WrittenMiddleware(func(Handler) func(context.Context, Conn, int) {
		return func(_ context.Context, _ Conn, n int) { delivered = n }
	})
	rt := protocolReuseRuntime(drop(h), conn)
	attempts := 0
	rt.sendStarter = func(Conn) error {
		attempts++
		if attempts == 1 {
			return ErrWouldBlock
		}
		return nil
	}
	rt.handler.HandleAccept(ctx, conn, 7)
	rt.handler.HandleData(ctx, conn, []byte("later"))
	wait := h.conns[conn]
	if wait == nil || wait.pendingDataBytes != 5 || !rt.flushPendingWork(ctx) {
		t.Fatal("accepted send did not retain the wait and its queued input across retry")
	}
	rt.onSend(ctx, &uring.CQEView{Res: 1}, int32(conn))
	if delivered != 0 || attempts != 3 || h.conns[conn] != wait {
		t.Fatal("partial write must preserve the wait and submit its suffix")
	}
	rt.onSend(ctx, &uring.CQEView{Res: 2}, int32(conn))
	if delivered != 3 || resumed || rt.sends[conn] != nil || h.conns[conn] != nil {
		t.Fatalf("written=%d resumed=%t, want a discarded wait and retired connection", delivered, resumed)
	}
	if wait.sv.Suspension != nil || wait.pendingData != nil || wait.pendingDataBytes != 0 {
		t.Fatal("suppressed write retained its suspension or pending data")
	}
}

func TestEffectWrittenClaimsOneResultAcrossPaths(t *testing.T) {
	const conn = Conn(74)
	ctx := context.Background()
	var rt *Runtime
	var results []int
	checking := false
	h := NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return kont.Bind(PerformSend(c, []byte("one")), func(n int) kont.Eff[struct{}] {
			results = append(results, n)
			return kont.Bind(PerformSend(c, []byte("two")), func(n int) kont.Eff[struct{}] {
				results = append(results, n)
				return RecvBind(c, func([]byte) kont.Eff[struct{}] { return PerformClose(c) })
			})
		})
	}, WithEffGuard(func(ConnContext) bool {
		if checking && rt.writtenCompletion.receipt != 0 {
			t.Fatal("receipt still available to guard code")
		}
		return true
	}))
	skip := WrittenMiddleware(func(Handler) func(context.Context, Conn, int) {
		return func(context.Context, Conn, int) {}
	})
	offset := WrittenMiddleware(func(next Handler) func(context.Context, Conn, int) {
		return func(ctx context.Context, c Conn, n int) { next.HandleWritten(ctx, c, n+1) }
	})
	// A miss, a claim with a transformed callback argument, then another visit.
	rt = protocolReuseRuntime(CombineHandlers(skip(h), offset(h), h), conn)
	state := newConnSendState(1, 3)
	rt.sends[conn] = state
	rt.sendStarter = func(Conn) error { return nil }
	rt.handler.HandleAccept(ctx, conn, 7)
	if state.items != 1 {
		t.Fatal("first send was not admitted")
	}
	first := &state.records[state.head]
	checking = true
	rt.onSend(ctx, &uring.CQEView{Res: 3}, int32(conn))
	if len(results) != 1 || results[0] != 3 || state.items != 1 || &state.records[state.head] != first || string(state.remaining()) != "two" {
		t.Fatalf("results=%v, want one original result and successor in the same slot", results)
	}
	rt.onSend(ctx, &uring.CQEView{Res: 3}, int32(conn))
	if len(results) != 2 || results[1] != 3 || state.items != 0 || !waitingFor[RecvDataOp](h.conns[conn]) {
		t.Fatalf("results=%v, want two completed sends and a live receive wait", results)
	}
}

func TestSuppressedWrittenPreservesReplacement(t *testing.T) {
	const conn = Conn(7)
	ctx := context.Background()
	var rt *Runtime
	h := NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return SendThen(c, []byte("x"), PerformClose(c))
	})
	replace := WrittenMiddleware(func(next Handler) func(context.Context, Conn, int) {
		return func(ctx context.Context, c Conn, _ int) {
			if err := rt.Close(c); err != nil {
				t.Fatal(err)
			}
			rt.openConn(c)
			rt.nextSendReceipt = ^sendReceipt(0) // Force receipt reuse on the new admission.
			next.HandleAccept(ctx, c, 8)
			next.HandleWritten(ctx, c, 1) // Forward the old notification after reuse.
		}
	})
	rt = protocolReuseRuntime(replace(h), conn)
	rt.sendStarter = func(Conn) error { return nil }
	rt.handler.HandleAccept(ctx, conn, 7)
	old := h.conns[conn]
	rt.onSend(ctx, &uring.CQEView{Res: 1}, int32(conn))
	if old == nil || old.sv.Suspension != nil {
		t.Fatal("disconnect retained the original wait")
	}
	if cc := h.conns[conn]; !waitingFor[SendDataOp](cc) || cc.sv.Ask().Listener != 8 || cc.admission != rt.sends[conn] {
		t.Fatal("unclaimed receipt retired a replacement")
	}
}

func TestEffHandlerWrittenCompletionCorrelatesLogicalSend(t *testing.T) {
	const conn = Conn(403)
	first := &acceptSendHandler{data: []byte("first")}
	rt := withTestSendStorage(&Runtime{
		opts:         DefaultRuntimeOptions(),
		connBufs:     map[Conn][]byte{conn: nil},
		closing:      make(map[Conn]struct{}),
		sends:        make(map[Conn]*connSendState),
		pendingConns: make(map[Conn]struct{}),
	})
	first.rt = rt
	eff := NewEffHandler(rt, func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
		return SendThen(conn, []byte("effect"), RecvBind(conn, func([]byte) kont.Eff[struct{}] {
			return kont.Pure(struct{}{})
		}))
	})
	submissions := 0
	rt.sendStarter = func(Conn) error {
		submissions++
		return nil
	}
	rt.handler = CombineHandlers(first, eff)

	rt.handler.HandleAccept(context.Background(), conn, 7)
	if first.err != nil {
		t.Fatalf("first Send: %v", first.err)
	}
	cc := eff.conns[conn]
	if !waitingFor[SendDataOp](cc) || cc.waitReceipt == 0 {
		t.Fatalf("effect wait = %#v, want receipt-indexed write", cc)
	}
	state := rt.sends[conn]
	if state == nil || state.items != 2 {
		t.Fatalf("send state = %#v, want one current and one queued send", state)
	}
	if state.records[state.head].handler != nil || state.records[(state.head+1)%len(state.records)].handler != eff || state.records[(state.head+1)%len(state.records)].receipt != cc.waitReceipt {
		t.Fatal("logical send ownership was not recorded on the queued effect send")
	}

	rt.onSend(context.Background(), &uring.CQEView{Res: int32(len(first.data))}, int32(conn))
	cc = eff.conns[conn]
	if !waitingFor[SendDataOp](cc) {
		t.Fatalf("foreign completion advanced effect wait: %#v", cc)
	}
	state = rt.sends[conn]
	if state == nil || state.items == 0 || state.records[state.head].handler != eff {
		t.Fatalf("current send after first completion = %#v, want effect-owned send", state)
	}

	rt.onSend(context.Background(), &uring.CQEView{Res: int32(len("effect"))}, int32(conn))
	cc = eff.conns[conn]
	if !waitingFor[RecvDataOp](cc) || cc.waitReceipt != 0 {
		t.Fatalf("matched completion wait = %#v, want unreceipted receive", cc)
	}
	if submissions != 2 {
		t.Fatalf("send submissions = %d, want 2", submissions)
	}
}

func TestEffHandlerDisconnectPreservesCloseWait(t *testing.T) {
	const conn = Conn(326)
	h := NewEffHandler(nil, nil)
	cc := &connCont{
		sv: newEffSuspensionView(t, conn, 7, CloseThen(conn, kont.Pure[struct{}](struct{}{}))),
	}
	h.conns[conn] = cc

	h.HandleDisconnect(context.Background(), conn)

	if h.conns[conn] != cc {
		t.Fatal("disconnect while waiting for close completion should preserve continuation")
	}
	if !waitingFor[CloseConnOp](cc) || cc.sv.Ask().Conn != conn {
		t.Fatalf("close wait state = %#v, want live close for conn %d", cc, conn)
	}
}

func TestEffHandlerCloseErrorBeforeCompletion(t *testing.T) {
	ctx := t.Context()
	mux := new(ServeMux)
	rt := newInternalTestRuntime(t, mux)
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer pair[1].Close()
	conn := Conn(pair[0].FD().Raw())
	// Arm the read before delivering accept so closing must cancel it.
	rt.openConn(conn)
	if err := rt.startRecv(conn, rt.sends[conn]); err != nil {
		t.Fatal(err)
	}

	h := NewEffHandler(rt, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return kont.Bind(PerformClose(c), func(struct{}) kont.Eff[struct{}] {
			t.Error("late close resumed the failed operation")
			return kont.Pure(struct{}{})
		})
	})
	mux.Handle(h)
	var wait *kont.Suspension[struct{}]
	rt.cancelStarter = func(takt.Token) (takt.Token, error) {
		rt.cancelStarter = nil // Allow Poll to retire the outstanding read.
		wait = h.conns[conn].sv.Extract()
		return 0, zcall.EIO
	}
	reports := 0
	mux.OnError(func(_ context.Context, err error) {
		reports++
		if err != zcall.EIO {
			t.Errorf("unexpected close error %v", err)
			return
		}
		if _, ok := h.ConnCtx(conn); ok || wait.TryDiscard() {
			t.Error("close wait still live during error notification")
		}
	})
	var closed bool
	mux.OnClose(func(context.Context, int32) { closed = true })
	mux.HandleAccept(ctx, conn, 7)
	pollNativeUntil(t, rt, func() bool { return closed })
	if reports != 1 {
		t.Fatalf("close errors = %d, want 1", reports)
	}
}

func TestEffHandlerCloseErrorAfterDescriptorReuse(t *testing.T) {
	const conn Conn = 7
	ctx := t.Context()
	mux := new(ServeMux)
	rt := newDispatchRuntimeForTest(mux, conn)
	completions := 0
	h := NewEffHandler(rt, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return kont.Then(PerformRecv(c), kont.Bind(PerformClose(c), func(struct{}) kont.Eff[struct{}] {
			completions++
			return kont.Pure(struct{}{})
		}))
	})
	defer h.HandleStop(ctx)
	mux.Handle(h)
	rec := new(sessionErrorRecorder)
	mux.OnError(rec.HandleError)
	// Close can deliver the callback before returning its error.
	rt.closeStarter = func(c Conn) error {
		delete(rt.closing, c)
		delete(rt.sends, c)
		mux.HandleClose(ctx, int32(c))
		if completions != 1 {
			t.Errorf("close completions before reuse = %d, want 1", completions)
		}
		rt.openConn(c)
		mux.HandleAccept(ctx, c, 8)
		return zcall.EIO
	}
	mux.HandleAccept(ctx, conn, 7)
	mux.HandleData(ctx, conn, []byte("x"))
	if len(rec.errors) != 1 || rec.errors[0] != zcall.EIO {
		t.Fatalf("close errors = %v, want one EIO", rec.errors)
	}
	if cc, ok := h.ConnCtx(conn); !ok || cc.Listener != 8 {
		t.Fatal("close error lost the replacement receive")
	}
}

func TestEffHandlerRegistrationAfterDescriptorReuse(t *testing.T) {
	const conn Conn = 7
	ctx := t.Context()
	mux := new(ServeMux)
	rt := protocolReuseRuntime(mux, conn)
	starts := 0
	h := NewEffHandler(rt, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		starts++
		if starts == 1 {
			return PerformClose(c)
		}
		return RecvBind(c, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})
	defer h.HandleStop(ctx)
	h.HandleAccept(ctx, conn, 7)
	h.HandleDisconnect(ctx, conn)
	if !waitingFor[CloseConnOp](h.conns[conn]) || rt.sends[conn] != nil {
		t.Fatal("expected a close wait for the retired connection")
	}

	// The descriptor is reused before the old close reaches the handler.
	rt.openConn(conn)
	mux.Handle(h)
	mux.HandleClose(ctx, int32(conn))
	mux.HandleAccept(ctx, conn, 8)
	if cc, ok := h.ConnCtx(conn); !ok || cc.Listener != 8 || starts != 2 {
		t.Fatalf("starts=%d context=%v active=%t, want the replacement active", starts, cc, ok)
	}
}

func TestEffHandlerResumeGuardFailureReportsAndDiscards(t *testing.T) {
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
	})
	const conn = Conn(327)
	h := NewEffHandler(rt, nil, WithEffGuardExpr(expr.False[ConnContext]()))
	cc := &connCont{
		sv: newEffSuspensionView(t, conn, 7, RecvBind(conn, func([]byte) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		})),
	}
	h.conns[conn] = cc

	h.HandleData(context.Background(), conn, []byte("payload"))

	if len(h.conns) != 0 {
		t.Fatalf("active continuations = %d, want 0 after guard failure", len(h.conns))
	}
	if cc.sv.Suspension != nil {
		t.Fatal("guard failure should discard the suspended continuation")
	}
	if len(rec.errors) != 1 {
		t.Fatalf("errors = %v, want one guard violation", rec.errors)
	}
	gv, ok := rec.errors[0].(*GuardViolation)
	if !ok || gv.Conn != conn || gv.Failed != "eff guard" {
		t.Fatalf("guard error = %#v, want eff guard for conn %d", rec.errors[0], conn)
	}
}

func TestEffHandlerStopDiscardsContinuations(t *testing.T) {
	const conn = Conn(328)
	h := NewEffHandler(nil, nil)
	cc := &connCont{
		sv: newEffSuspensionView(t, conn, 7, RecvBind(conn, func([]byte) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		})),
	}
	h.conns[conn] = cc

	h.HandleStop(context.Background())

	if len(h.conns) != 0 {
		t.Fatalf("active continuations = %d, want 0 after stop", len(h.conns))
	}
	if cc.sv.Suspension != nil {
		t.Fatal("stop should discard the suspended continuation")
	}
}

func TestEffHandlerQueuesPipelinedDataUntilReceiveWait(t *testing.T) {
	const conn = Conn(330)
	var received []string
	eff := SendThen(conn, []byte("outbound"), RecvBind(conn, func(first []byte) kont.Eff[struct{}] {
		received = append(received, string(first))
		return RecvBind(conn, func(second []byte) kont.Eff[struct{}] {
			received = append(received, string(second))
			return kont.Pure(struct{}{})
		})
	}))
	h := NewEffHandler(nil, nil)
	cc := &connCont{
		sv: newEffSuspensionView(t, conn, 7, eff),
	}
	h.conns[conn] = cc

	first := []byte("one")
	second := []byte("two")
	h.HandleData(context.Background(), conn, first)
	h.HandleData(context.Background(), conn, second)
	copy(first, "xxx")
	copy(second, "yyy")

	if len(cc.pendingData) != 2 || cc.pendingDataBytes != 6 {
		t.Fatalf("pending data = (%d,%d), want (2,6)", len(cc.pendingData), cc.pendingDataBytes)
	}
	h.HandleWritten(context.Background(), conn, len("outbound"))

	if len(received) != 2 || received[0] != "one" || received[1] != "two" {
		t.Fatalf("received = %v, want [one two]", received)
	}
	if _, ok := h.conns[conn]; ok {
		t.Fatal("terminal drain retained the continuation")
	}
	if cc.pendingData != nil || cc.pendingDataBytes != 0 {
		t.Fatalf("pending data retained after completion: %#v", cc)
	}
}

func TestEffHandlerPreservesEmptyReceives(t *testing.T) {
	const conn = Conn(1)
	for _, path := range []string{"direct", "queued"} {
		t.Run(path, func(t *testing.T) {
			ctx := t.Context()
			var got [][]byte
			role := RecvBind(conn, func(first []byte) kont.Eff[struct{}] {
				got = append(got, first)
				return RecvBind(conn, func(second []byte) kont.Eff[struct{}] {
					got = append(got, second)
					return kont.Pure(struct{}{})
				})
			})
			if path == "queued" {
				role = SendThen(conn, []byte("x"), role)
			}
			h := NewEffHandler(nil, nil, WithEffPendingDataLimit(2))
			cc := &connCont{sv: newEffSuspensionView(t, conn, 7, role)}
			h.park(cc, 0)
			h.HandleData(ctx, conn, []byte{})
			h.HandleData(ctx, conn, nil)
			if path == "queued" {
				if len(got) != 0 || cc.pendingDataBytes != 2 {
					t.Fatalf("before write completion got %#v, pending cost %d", got, cc.pendingDataBytes)
				}
				h.HandleWritten(ctx, conn, 1)
			}
			if len(got) != 2 || got[0] == nil || len(got[0]) != 0 || got[1] != nil {
				t.Fatalf("received %#v, want an empty slice then nil", got)
			}
			if cc.pendingDataBytes != 0 || len(h.conns) != 0 {
				t.Fatal("finished role retained queued input or a pending operation")
			}
		})
	}
}

func TestEffHandlerDirectReceiveOwnsDataBeforeSuccessorSuspends(t *testing.T) {
	const conn = Conn(332)
	var retained []byte
	eff := RecvBind(conn, func(first []byte) kont.Eff[struct{}] {
		retained = first
		return RecvBind(conn, func([]byte) kont.Eff[struct{}] {
			return kont.Pure(struct{}{})
		})
	})
	h := NewEffHandler(nil, nil)
	cc := &connCont{
		sv: newEffSuspensionView(t, conn, 7, eff),
	}
	h.conns[conn] = cc

	data := []byte("owned")
	h.HandleData(context.Background(), conn, data)
	copy(data, "xxxxx")

	if got := string(retained); got != "owned" {
		t.Fatalf("retained direct receive = %q, want owned copy %q", got, "owned")
	}
	if !waitingFor[RecvDataOp](cc) {
		t.Fatalf("successor wait = %#v, want suspended receive", cc)
	}
}

func TestEffHandlerPendingDataOverflowReportsClosesAndClears(t *testing.T) {
	const conn = Conn(331)
	rec := &sessionErrorRecorder{}
	closed := false
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
		sends:    make(map[Conn]*connSendState),
		routes:   newTokenRouteTable[runtimeCompletionRoute](),
		closeStarter: func(got Conn) error {
			closed = got == conn
			return nil
		},
	})
	h := NewEffHandler(rt, nil, WithEffPendingDataLimit(3))
	cc := &connCont{
		admission: connAdmission(rt, conn),
		sv:        newEffSuspensionView(t, conn, 7, SendThen(conn, []byte("outbound"), kont.Pure(struct{}{}))),
	}
	h.conns[conn] = cc

	h.HandleData(context.Background(), conn, []byte("four"))

	if len(rec.errors) != 1 || !errors.Is(rec.errors[0], ErrEffPendingDataFull) {
		t.Fatalf("errors = %v, want ErrEffPendingDataFull", rec.errors)
	}
	if !closed {
		t.Fatal("pending data overflow did not close the connection")
	}
	if cc.sv.Suspension != nil || cc.pendingData != nil || cc.pendingDataBytes != 0 {
		t.Fatalf("overflow retained continuation state: %#v", cc)
	}
	if _, ok := h.conns[conn]; ok {
		t.Fatal("overflow retained the continuation route")
	}
}

func TestEffHandlerOnlyMatchingCallbackCanAnswer(t *testing.T) {
	const conn = Conn(329)
	ctx := context.Background()
	var got string
	h := NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return RecvBind(c, func(data []byte) kont.Eff[struct{}] {
			got += string(data)
			return kont.Pure(struct{}{})
		})
	})
	h.HandleAccept(ctx, conn, 7)
	cc := h.conns[conn]
	if !waitingFor[RecvDataOp](cc) {
		t.Fatal("missing receive")
	}
	before := cc.sv
	h.HandleConnect(ctx, conn)
	h.HandleWritten(ctx, conn, 1)
	h.HandleClose(ctx, int32(conn))
	if h.conns[conn] != cc || cc.sv != before || got != "" {
		t.Fatal("unrelated callback changed the receive")
	}
	h.HandleData(ctx, conn, []byte("one"))
	h.HandleData(ctx, conn, []byte("two"))
	if got != "one" || len(h.conns) != 0 {
		t.Fatalf("received %q, %d waits remain", got, len(h.conns))
	}
}

func TestEffHandlerNestedInputOrder(t *testing.T) {
	ctx := t.Context()
	const conn Conn = 1
	var h *EffHandler
	var got string
	deliver := func(b byte) {
		data := []byte{b}
		h.HandleData(ctx, conn, data)
		data[0] = 'x'
	}
	checks := 0
	h = NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return RecvBind(c, func(first []byte) kont.Eff[struct{}] {
			got += string(first)
			deliver('c')
			return RecvBind(c, func(second []byte) kont.Eff[struct{}] {
				got += string(second)
				return RecvBind(c, func(third []byte) kont.Eff[struct{}] {
					got += string(third)
					return kont.Pure(struct{}{})
				})
			})
		})
	}, WithEffGuard(func(view ConnContext) bool {
		checks++
		if checks == 2 {
			if current, ok := h.ConnCtx(conn); !ok || current != view {
				t.Fatal("lost the current context during the guard")
			}
			deliver('b')
		}
		return true
	}), WithEffPendingDataLimit(2))
	defer h.HandleStop(ctx)
	h.HandleAccept(ctx, conn, 7)
	deliver('a')
	if got != "abc" || checks != 4 || len(h.conns) != 0 {
		t.Fatalf("received %q, checks=%d, waits=%d", got, checks, len(h.conns))
	}
}

func TestEffHandlerAbortBeforeNotification(t *testing.T) {
	for _, cause := range []string{"denied", "overflow"} {
		t.Run(cause, func(t *testing.T) {
			ctx := t.Context()
			const conn Conn = 1
			var h *EffHandler
			checks, reports, resumes := 0, 0, 0
			h = NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
				return RecvBind(c, func([]byte) kont.Eff[struct{}] {
					resumes++
					return kont.Pure(struct{}{})
				})
			}, WithEffGuard(func(ConnContext) bool {
				checks++
				if checks == 2 {
					if cause == "denied" {
						return false
					}
					h.HandleData(ctx, conn, []byte("over"))
				}
				return true
			}), WithEffPendingDataLimit(1))
			mux := new(ServeMux)
			mux.OnError(func(_ context.Context, err error) {
				reports++
				var guard *GuardViolation
				if cause == "denied" && !errors.As(err, &guard) || cause == "overflow" && err != ErrEffPendingDataFull {
					t.Fatalf("unexpected error %v", err)
				}
				if _, ok := h.ConnCtx(conn); ok {
					t.Error("failed wait still visible to the error handler")
				}
				if reports == 1 {
					h.HandleData(ctx, conn, nil)
				}
			})
			rt := protocolReuseRuntime(CombineHandlers(h, mux), conn)
			h.HandleAccept(ctx, conn, 7)
			wait := h.conns[conn].sv.Extract()
			h.HandleData(ctx, conn, []byte("a"))
			if wait.TryDiscard() {
				t.Fatal("aborted receive was left unclaimed")
			}
			if reports != 1 || resumes != 0 || checks != 2 || rt.sends[conn] != nil || len(h.conns) != 0 {
				t.Fatalf("reports=%d resumes=%d checks=%d open=%t waits=%d", reports, resumes, checks, rt.sends[conn] != nil, len(h.conns))
			}
		})
	}
}

func TestEffHandlerCloseGuardOwnsReply(t *testing.T) {
	ctx := t.Context()
	const conn Conn = 1
	var h *EffHandler
	checks, resumes := 0, 0
	h = NewEffHandler(nil, nil, WithEffGuard(func(ConnContext) bool {
		checks++
		if checks == 1 {
			h.HandleClose(ctx, int32(conn))
			return false
		}
		return true
	}))
	wait := kont.Bind(PerformClose(conn), func(struct{}) kont.Eff[struct{}] {
		resumes++
		return kont.Pure(struct{}{})
	})
	h.park(&connCont{sv: newEffSuspensionView(t, conn, 7, wait)}, 0)
	h.HandleClose(ctx, int32(conn))
	if checks != 1 || resumes != 0 || len(h.conns) != 0 {
		t.Fatalf("checks=%d resumes=%d waits=%d", checks, resumes, len(h.conns))
	}
}

func TestEffHandlerGuardRetiresWait(t *testing.T) {
	const conn = Conn(330)
	ctx := context.Background()
	var h *EffHandler
	h = NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		return RecvBind(c, func([]byte) kont.Eff[struct{}] {
			t.Fatal("resumed after disconnect")
			return kont.Pure(struct{}{})
		})
	}, WithEffGuard(func(c ConnContext) bool {
		if _, ok := h.ConnCtx(c.Conn); ok {
			h.HandleDisconnect(ctx, c.Conn)
		}
		return true
	}))
	h.HandleAccept(ctx, conn, 7)
	if !waitingFor[RecvDataOp](h.conns[conn]) {
		t.Fatal("missing receive")
	}
	h.HandleData(ctx, conn, []byte("one"))
	if len(h.conns) != 0 {
		t.Fatal("guard left a retired receive pending")
	}
}

func TestEffHandlerCloseFallbackRejectsForeignContinuation(t *testing.T) {
	const (
		closeConn = Conn(-1)
		sendConn  = Conn(-2)
	)
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		connBufs: map[Conn][]byte{closeConn: nil, sendConn: nil},
		closing:  make(map[Conn]struct{}),
		sends:    make(map[Conn]*connSendState),
	})
	h := NewEffHandler(rt, func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
		return CloseThen(conn, SendThen(sendConn, []byte("next"), kont.Pure[struct{}](struct{}{})))
	})
	rt.handler = CombineHandlers(rec, h)
	rt.closeStarter = func(conn Conn) error {
		delete(rt.closing, conn)
		delete(rt.sends, conn)
		rt.handler.HandleClose(context.Background(), int32(conn))
		return nil
	}

	h.HandleAccept(context.Background(), closeConn, 7)

	if len(h.conns) != 0 {
		t.Fatalf("active continuations = %d, want 0 after post-close rejection", len(h.conns))
	}
	if len(rec.errors) != 1 || !errors.Is(rec.errors[0], ErrClosed) {
		t.Fatalf("errors = %v, want ErrClosed", rec.errors)
	}
	if _, ok := rt.closing[sendConn]; ok {
		t.Fatal("close fallback closed the foreign connection")
	}
}

func TestEffHandlerCloseCompletionDiscardsPostCloseWait(t *testing.T) {
	tests := []struct {
		name string
		next func(Conn) kont.Eff[struct{}]
	}{
		{
			name: "recv",
			next: func(conn Conn) kont.Eff[struct{}] {
				return kont.Then[kont.Resumed, []byte, struct{}](
					PerformRecv(conn),
					kont.Pure[struct{}](struct{}{}),
				)
			},
		},
		{
			name: "close",
			next: func(conn Conn) kont.Eff[struct{}] {
				return CloseThen(conn, kont.Pure[struct{}](struct{}{}))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const conn = Conn(-3)
			rec := &sessionErrorRecorder{}
			rt := withTestSendStorage(&Runtime{
				connBufs: map[Conn][]byte{conn: nil},
				closing:  make(map[Conn]struct{}),
				sends:    make(map[Conn]*connSendState),
			})
			h := NewEffHandler(rt, func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
				return CloseThen(conn, tt.next(conn))
			})
			rt.handler = CombineHandlers(rec, h)
			rt.closeStarter = func(closed Conn) error {
				delete(rt.closing, closed)
				delete(rt.sends, closed)
				rt.handler.HandleClose(context.Background(), int32(closed))
				return nil
			}

			h.HandleAccept(context.Background(), conn, 7)

			if len(h.conns) != 0 {
				t.Fatalf("active continuations = %d, want 0 after close completion", len(h.conns))
			}
			if len(rec.errors) != 1 || !errors.Is(rec.errors[0], ErrClosed) {
				t.Fatalf("errors = %v, want ErrClosed", rec.errors)
			}
		})
	}
}

func TestEffHandlerRejectsCrossConnectionAcquisition(t *testing.T) {
	tests := []struct {
		name     string
		protocol func(Conn, *Runtime) kont.Eff[struct{}]
	}{
		{
			name: "accept",
			protocol: func(_ Conn, _ *Runtime) kont.Eff[struct{}] {
				return kont.Then[kont.Resumed, Conn, struct{}](
					PerformAccept(Listener(99)),
					kont.Pure[struct{}](struct{}{}),
				)
			},
		},
		{
			name: "dial",
			protocol: func(_ Conn, _ *Runtime) kont.Eff[struct{}] {
				return kont.Then[kont.Resumed, Conn, struct{}](
					PerformDial("tcp", "127.0.0.1:1"),
					kont.Pure[struct{}](struct{}{}),
				)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const conn = Conn(55)
			h := NewEffHandler(nil, tt.protocol)

			h.HandleAccept(context.Background(), conn, Listener(7))

			if len(h.conns) != 0 {
				t.Fatalf("active continuations = %d, want 0", len(h.conns))
			}
		})
	}
}

type unsupportedTestOp struct {
	kont.Phantom[struct{}]
}

func TestEffHandlerUnsupportedEffectAbortsAndClosesAmbientConn(t *testing.T) {
	const conn = Conn(404)
	eff := kont.Perform[unsupportedTestOp, struct{}](unsupportedTestOp{})

	for _, entry := range []string{"stepEffects", "accept", "data"} {
		t.Run(entry, func(t *testing.T) {
			rec := &sessionErrorRecorder{}
			rt := withTestSendStorage(&Runtime{
				handler:      rec,
				connBufs:     map[Conn][]byte{conn: nil},
				closing:      make(map[Conn]struct{}),
				sends:        make(map[Conn]*connSendState),
				closeStarter: func(Conn) error { return nil },
			})
			h := NewEffHandler(rt, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
				if entry == "data" {
					return RecvBind(c, func([]byte) kont.Eff[struct{}] { return eff })
				}
				return eff
			})
			switch entry {
			case "stepEffects":
				cc := &connCont{sv: newEffSuspensionView(t, conn, 7, eff), admission: connAdmission(rt, conn)}
				h.stepEffects(context.Background(), cc)
				if cc.sv.Suspension != nil {
					t.Fatal("unsupported effect retained the suspended continuation")
				}
			case "accept":
				h.HandleAccept(context.Background(), conn, 7)
			case "data":
				h.HandleAccept(context.Background(), conn, 7)
				h.HandleData(context.Background(), conn, []byte("x"))
			}
			if len(h.conns) != 0 {
				t.Fatalf("active continuations = %d, want 0", len(h.conns))
			}
			if len(rec.errors) != 1 || !errors.Is(rec.errors[0], ErrUnsupportedEffect) {
				t.Fatalf("errors = %v, want ErrUnsupportedEffect", rec.errors)
			}
			if _, ok := rt.closing[conn]; !ok {
				t.Fatal("unsupported effect did not close the ambient connection")
			}
		})
	}
}

func TestEffHandlerRejectsRuntimeDependentEffectsWithoutRuntime(t *testing.T) {
	tests := []struct {
		name     string
		protocol func(Conn, *Runtime) kont.Eff[struct{}]
	}{
		{
			name: "send",
			protocol: func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
				return SendThen(conn, []byte("payload"), kont.Pure[struct{}](struct{}{}))
			},
		},
		{
			name: "close",
			protocol: func(conn Conn, _ *Runtime) kont.Eff[struct{}] {
				return CloseThen(conn, kont.Pure[struct{}](struct{}{}))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const conn = Conn(56)
			h := NewEffHandler(nil, tt.protocol)

			h.HandleAccept(context.Background(), conn, Listener(8))

			if len(h.conns) != 0 {
				t.Fatalf("active continuations = %d, want 0", len(h.conns))
			}
		})
	}
}
