// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"slices"
	"testing"

	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/uring"
)

type sessionLifecycleRecorder struct {
	NoopHandler
	accepted     []Conn
	disconnected []Conn
	stopped      int
}

func (r *sessionLifecycleRecorder) HandleAccept(_ context.Context, conn Conn, _ Listener) {
	r.accepted = append(r.accepted, conn)
}

func (r *sessionLifecycleRecorder) HandleDisconnect(_ context.Context, conn Conn) {
	r.disconnected = append(r.disconnected, conn)
}

func (r *sessionLifecycleRecorder) HandleStop(context.Context) {
	r.stopped++
}

type sessionErrorRecorder struct {
	NoopHandler
	errors []error
}

func (r *sessionErrorRecorder) HandleError(_ context.Context, err error) {
	r.errors = append(r.errors, err)
}

func recvThenClose() kont.Eff[struct{}] {
	return sess.RecvBind(func([]byte) kont.Eff[struct{}] {
		return sess.CloseDone(struct{}{})
	})
}

func TestSessionMiddlewareWakesOnlyCurrentPeer(t *testing.T) {
	var peer *sess.Endpoint
	h := SessionMiddleware(func(_ Conn, p *sess.Endpoint) kont.Eff[struct{}] {
		peer = p
		return sess.SendThen(42, kont.Pure(struct{}{}))
	})(NoopHandler{})
	ctx := context.Background()
	const conn Conn = 88
	h.HandleAccept(ctx, conn, 1)
	old := peer
	h.HandleDisconnect(ctx, conn)
	h.HandleAccept(ctx, conn, 2)
	defer h.HandleDisconnect(ctx, conn)

	w := h.(SessionWaker)
	if w.WakeSession(ctx, conn, old) {
		t.Fatal("the disconnected peer woke the replacement session")
	}
	_, recv := sess.Step(sess.ExprRecvBind(kont.ExprReturn[int]))
	_, pending, err := sess.Advance(peer, recv)
	if err != iox.ErrWouldBlock || pending != recv {
		t.Fatalf("receive before wake = %v, %v, want the same pending receive", pending, err)
	}
	if !w.WakeSession(ctx, conn, peer) {
		t.Fatal("the current peer did not wake its session")
	}
	if got, next, err := sess.Advance(peer, pending); err != nil || next != nil || got != 42 {
		t.Fatalf("receive after wake = %d, %v, %v, want 42 and completion", got, next, err)
	}
}

func TestSessionMiddlewareAdvancesAndCleansUp(t *testing.T) {
	h := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	})(NoopHandler{}).(*sessionHandler)

	const conn = Conn(88)
	h.HandleAccept(context.Background(), conn, 9)
	if _, ok := h.sessions[conn]; !ok {
		t.Fatal("session should be tracked after accept")
	}

	h.HandleData(context.Background(), conn, []byte("payload"))
	if _, ok := h.sessions[conn]; ok {
		t.Fatal("ready send-then-close session should be removed after data progress")
	}

	h.HandleWritten(context.Background(), conn, len("session"))
	if _, ok := h.sessions[conn]; ok {
		t.Fatal("session should be removed after protocol completion")
	}
}

func TestSessionMiddlewareDisconnectAndStopCleanup(t *testing.T) {
	rec := &sessionLifecycleRecorder{}
	h := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	})(rec).(*sessionHandler)

	ctx := context.Background()
	h.HandleAccept(ctx, 101, 9)
	h.HandleAccept(ctx, 102, 9)
	if len(h.sessions) != 2 {
		t.Fatalf("sessions after accepts = %d, want 2", len(h.sessions))
	}
	if len(rec.accepted) != 2 {
		t.Fatalf("accepted = %v, want two forwarded accepts", rec.accepted)
	}

	h.HandleDisconnect(ctx, 101)
	if _, ok := h.sessions[101]; ok {
		t.Fatal("disconnect should discard the session for conn 101")
	}
	if _, ok := h.sessions[102]; !ok {
		t.Fatal("disconnect should not discard unrelated sessions")
	}
	if len(rec.disconnected) != 1 || rec.disconnected[0] != 101 {
		t.Fatalf("disconnected = %v, want [101]", rec.disconnected)
	}

	h.HandleStop(ctx)
	if len(h.sessions) != 0 {
		t.Fatalf("sessions after stop = %d, want 0", len(h.sessions))
	}
	if rec.stopped != 1 {
		t.Fatalf("stopped = %d, want 1", rec.stopped)
	}
}

func TestSessionMiddlewareAcceptGuardRejects(t *testing.T) {
	rec := &sessionLifecycleRecorder{}
	h := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	}, WithSessionMwGuardExpr(expr.False[ConnContext]()))(rec).(*sessionHandler)

	const conn = Conn(111)
	h.HandleAccept(context.Background(), conn, 7)

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("guard-rejected accept should not track a session")
	}
	if len(rec.accepted) != 1 || rec.accepted[0] != conn {
		t.Fatalf("accepted = %v, want forwarded guarded accept", rec.accepted)
	}
}

func TestSessionHandlerLifecycleCleanup(t *testing.T) {
	h := NewSessionHandler(nil, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return recvThenClose()
	})

	ctx := context.Background()
	h.HandleAccept(ctx, 201, 7)
	if _, ok := h.sessions[201]; !ok {
		t.Fatal("session handler should track accepted sessions")
	}

	h.HandleDisconnect(ctx, 201)
	if _, ok := h.sessions[201]; ok {
		t.Fatal("disconnect should discard the standalone session")
	}

	h.HandleClose(ctx, 201)
	h.HandleAccept(ctx, 202, 7)
	h.HandleAccept(ctx, 203, 7)
	if len(h.sessions) != 2 {
		t.Fatalf("sessions before stop = %d, want 2", len(h.sessions))
	}

	h.HandleStop(ctx)
	if len(h.sessions) != 0 {
		t.Fatalf("sessions after stop = %d, want 0", len(h.sessions))
	}
}

func TestSessionHandlerAcceptGuardRejectsAndReports(t *testing.T) {
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
	})
	h := NewSessionHandler(rt, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	}, WithSessionGuardExpr(expr.False[ConnContext]()))

	const conn = Conn(211)
	rt.openConn(conn)
	rt.closeStarter = func(Conn) error { return nil }
	h.HandleAccept(context.Background(), conn, 7)

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("guard-rejected accept should not track a standalone session")
	}
	if len(rec.errors) != 1 {
		t.Fatalf("errors = %v, want one guard violation", rec.errors)
	}
	gv, ok := rec.errors[0].(*GuardViolation)
	if !ok || gv.Conn != conn || gv.Failed != "session accept guard" {
		t.Fatalf("guard error = %#v, want session accept guard for conn %d", rec.errors[0], conn)
	}
}

// Keep graph cleanup but suppress optional disconnect delivery. There are
// no kernel targets, so the close hook can retire the descriptor at once.
func protocolReuseRuntime(h Handler, conn Conn) *Runtime {
	root := DisconnectMiddleware(func(Handler) func(context.Context, Conn) {
		return func(context.Context, Conn) {}
	})(h)
	rt := newDispatchRuntimeForTest(root, conn)
	rt.closeStarter = func(c Conn) error {
		delete(rt.closing, c)
		delete(rt.sends, c)
		return nil
	}
	return rt
}

func TestProtocolFactoryCloseAllowsReusedAccept(t *testing.T) {
	const conn = Conn(42)
	starts := 0
	h := NewEffHandler(nil, func(c Conn, rt *Runtime) kont.Eff[struct{}] {
		starts++
		if starts == 1 {
			if err := rt.Close(c); err != nil {
				t.Fatal(err)
			}
		}
		return RecvBind(c, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})
	rt := protocolReuseRuntime(CombineHandlers(h, h), conn)
	ctx := context.Background()
	rt.handler.HandleAccept(ctx, conn, 7)
	rt.openConn(conn)
	rt.handler.HandleAccept(ctx, conn, 8)
	if cc, ok := h.ConnCtx(conn); !ok || cc.Listener != 8 || starts != 2 {
		t.Fatalf("starts=%d context=%v active=%t, want only the replacement active", starts, cc, ok)
	}
}

func TestProtocolAcceptPerInstance(t *testing.T) {
	const conn, other = Conn(41), Conn(42)
	starts := 0
	session := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
		starts++
		return kont.Pure(struct{}{})
	})
	a, b := session(NoopHandler{}), session(NoopHandler{})
	root := CombineHandlers(a, b, a, b)
	rt := protocolReuseRuntime(root, conn)
	rt.openConn(other)
	ctx := context.Background()
	rt.handler.HandleAccept(ctx, conn, 7)
	rt.handler.HandleAccept(ctx, other, 7)
	if starts != 4 {
		t.Fatalf("starts=%d, want one per connection and instance", starts)
	}
	if n := testing.AllocsPerRun(100, func() {
		rt.handler.HandleAccept(ctx, conn, 7)
		rt.handler.HandleAccept(ctx, other, 7)
	}); n != 0 || starts != 4 {
		t.Fatalf("repeat visits allocated %g, total starts=%d", n, starts)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	rt.openConn(conn)
	rt.handler.HandleAccept(ctx, conn, 8)
	rt.handler.HandleAccept(ctx, other, 7)
	if starts != 6 {
		t.Fatalf("starts=%d, want only the reused descriptor to start again", starts)
	}
}

func TestStandaloneAcceptPreservesParkedProtocol(t *testing.T) {
	ctx := context.Background()
	sessions, effects := 0, 0
	s := NewSessionHandler(nil, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		sessions++
		return recvThenClose()
	})
	e := NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
		effects++
		return RecvBind(c, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})
	root := CombineHandlers(s, e)
	for _, c := range []Conn{1, 2, 1} {
		root.HandleAccept(ctx, c, 7)
	}
	if sessions != 2 || effects != 2 {
		t.Fatalf("sessions=%d effects=%d, want one per parked connection", sessions, effects)
	}
	root.HandleDisconnect(ctx, 1)
	root.HandleAccept(ctx, 1, 7)
	if sessions != 3 || effects != 3 {
		t.Fatalf("sessions=%d effects=%d, want a fresh start after disconnect", sessions, effects)
	}
	root.HandleStop(ctx)
}

func TestSharedSessionAcceptKeepsFirstPeer(t *testing.T) {
	const conn = Conn(42)
	var first *sess.Endpoint
	starts, resumes := 0, 0
	h := NewSessionHandler(nil, func(_ Conn, peer *sess.Endpoint, _ *Runtime) kont.Eff[struct{}] {
		starts++
		if first == nil {
			first = peer
		}
		return sess.RecvBind(func(int) kont.Eff[struct{}] {
			resumes++
			return recvThenClose()
		})
	})
	root := CombineHandlers(h, h)
	rt := newDispatchRuntimeForTest(root, conn)
	ctx := context.Background()
	rt.handler.HandleAccept(ctx, conn, 7)
	sess.Exec(first, sess.SendThen(1, kont.Pure(struct{}{})))
	h.HandleWritten(ctx, conn, 1)
	if starts != 1 || resumes != 1 {
		t.Fatalf("starts=%d resumes from original peer=%d, want one each", starts, resumes)
	}
}

func TestSharedSessionMiddlewareAccept(t *testing.T) {
	const conn, other = Conn(0), Conn(1)
	for _, kind := range []string{"pure", "rejected", "pending"} {
		t.Run(kind, func(t *testing.T) {
			var rt *Runtime
			var downstream CountingHandler
			starts := 0
			h := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
				starts++
				if kind == "pure" {
					return kont.Pure(struct{}{})
				}
				return recvThenClose()
			}, WithSessionMwGuard(func(ConnContext) bool { return kind != "rejected" }))(&downstream)
			mux := new(ServeMux)
			mux.Handle(h)
			mux.OnAccept(func(context.Context, Conn, Listener) {
				if err := rt.Close(other); err != nil {
					t.Fatal(err)
				}
			})
			mux.Handle(h)
			rt = protocolReuseRuntime(mux, conn)
			for admission := 1; admission <= 2; admission++ {
				rt.openConn(other)
				rt.handler.HandleAccept(context.Background(), conn, 7)
				if starts != admission || downstream.Accepted != int64(2*admission) {
					t.Fatalf("admission %d: starts=%d forwarded=%d", admission, starts, downstream.Accepted)
				}
				if err := rt.Close(conn); err != nil {
					t.Fatal(err)
				}
				if admission == 1 {
					rt.openConn(conn)
				}
			}
		})
	}
}

func TestProtocolInputDuringDisconnect(t *testing.T) {
	for _, kind := range []string{"receive", "send", "close", "session", "session-middleware"} {
		t.Run(kind, func(t *testing.T) {
			const conn Conn = 42
			ctx := t.Context()
			var role Handler
			checks, disconnects, completions := 0, 0, 0
			guard := func(ConnContext) bool {
				checks++
				return true
			}
			switch kind {
			case "session":
				role = NewSessionHandler(nil, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
					return recvThenClose()
				}, WithSessionGuard(guard))
			case "session-middleware":
				role = SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
					return recvThenClose()
				}, WithSessionMwGuard(guard))(NoopHandler{})
			default:
				role = NewEffHandler(nil, func(c Conn, _ *Runtime) kont.Eff[struct{}] {
					switch kind {
					case "close":
						return kont.Bind(PerformClose(c), func(struct{}) kont.Eff[struct{}] {
							completions++
							return kont.Pure(struct{}{})
						})
					case "send":
						return SendThen(c, []byte("x"), kont.Pure(struct{}{}))
					default:
						return RecvBind(c, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
					}
				}, WithEffGuard(guard), WithEffPendingDataLimit(1))
			}

			// Flush a buffered event before the role sees disconnect. For a send,
			// close inside the write callback while its receipt is still on offer.
			var rt *Runtime
			retire := func(c Conn) {
				if err := rt.Close(c); err != nil {
					t.Fatal(err)
				}
			}
			mux := new(ServeMux)
			mux.OnWritten(func(_ context.Context, c Conn, _ int) { retire(c) })
			mux.OnDisconnect(func(ctx context.Context, c Conn) {
				disconnects++
				if kind == "send" || kind == "session-middleware" {
					role.HandleWritten(ctx, c, 1)
				} else {
					role.HandleData(ctx, c, []byte("tail"))
				}
			})
			mux.OnError(func(_ context.Context, err error) { t.Errorf("unexpected error %v", err) })
			mux.Handle(role)
			rt = newDispatchRuntimeForTest(mux, conn)
			rt.sendStarter = func(Conn) error { return nil }
			rt.closeStarter = func(c Conn) error {
				mux.HandleClose(ctx, int32(c))
				return nil
			}
			mux.HandleAccept(ctx, conn, 7)
			wantChecks, wantCompletions := 1, 0
			switch kind {
			case "send":
				rt.onSend(ctx, &uring.CQEView{Res: 1}, int32(conn))
			case "close":
				wantChecks, wantCompletions = 2, 1
			default:
				retire(conn)
			}
			if disconnects != 1 || checks != wantChecks || completions != wantCompletions {
				t.Fatalf("disconnects=%d checks=%d close completions=%d", disconnects, checks, completions)
			}
		})
	}
}

func TestProtocolStartChecksAdmission(t *testing.T) {
	for _, runner := range []string{"effect", "session"} {
		for _, tc := range []struct {
			closeAt string
			want    []string
		}{
			{"factory", []string{"factory"}},
			{"evaluation", []string{"factory", "evaluation"}},
			{"guard", []string{"factory", "evaluation", "guard"}},
			{"live", []string{"factory", "evaluation", "guard"}},
		} {
			t.Run(runner+"/"+tc.closeAt, func(t *testing.T) {
				const conn = Conn(213)
				rt := newFanoutRuntime(conn)
				admission := connAdmission(rt, conn)
				rt.closeStarter = func(Conn) error { return nil }
				var calls []string
				visit := func(stage string) {
					calls = append(calls, stage)
					if stage == tc.closeAt {
						if err := rt.Close(conn); err != nil {
							t.Fatal(err)
						}
					}
				}
				start := func(next kont.Eff[struct{}]) kont.Eff[struct{}] {
					visit("factory")
					return kont.Bind(kont.Pure(conn), func(Conn) kont.Eff[struct{}] {
						visit("evaluation")
						return next
					})
				}
				guard := func(ConnContext) bool {
					visit("guard")
					return true
				}
				var h interface {
					Handler
					ConnCtx(Conn) (ConnContext, bool)
				}
				if runner == "effect" {
					h = NewEffHandler(rt, func(Conn, *Runtime) kont.Eff[struct{}] {
						return start(RecvBind(conn, func([]byte) kont.Eff[struct{}] {
							return kont.Pure(struct{}{})
						}))
					}, WithEffGuard(guard))
				} else {
					h = NewSessionHandler(rt, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
						return start(recvThenClose())
					}, WithSessionGuard(guard))
				}
				rt.handler = h
				h.HandleAccept(t.Context(), conn, 7)
				_, pending := h.ConnCtx(conn)
				live := tc.closeAt == "live"
				if !slices.Equal(calls, tc.want) || pending != live || rt.isClosing(conn) == live {
					t.Fatalf("calls=%v pending=%t closing=%t", calls, pending, rt.isClosing(conn))
				}
				if admission == nil || rt.sends[conn] != admission {
					t.Fatal("expected the original send state through close submission")
				}
				h.HandleStop(t.Context())
			})
		}
	}
}

func TestSessionHandlerCloseBeforeSuccessorGuard(t *testing.T) {
	const conn = Conn(213)
	rec := &sessionErrorRecorder{}
	rt := &Runtime{
		handler:      rec,
		connBufs:     make(map[Conn][]byte),
		closing:      make(map[Conn]struct{}),
		closeStarter: func(Conn) error { return nil },
	}
	rt.openConn(conn)
	checks := 0
	h := NewSessionHandler(rt, func(c Conn, peer *sess.Endpoint, rt *Runtime) kont.Eff[struct{}] {
		sess.Exec(peer, sess.SendThen(1, kont.Pure(struct{}{})))
		return sess.RecvBind(func(int) kont.Eff[struct{}] {
			if err := rt.Close(c); err != nil {
				t.Fatal(err)
			}
			return recvThenClose()
		})
	}, WithSessionGuard(func(ConnContext) bool {
		checks++
		return !rt.isClosing(conn)
	}))
	h.HandleAccept(context.Background(), conn, 7)
	if !rt.isClosing(conn) || checks != 1 || len(rec.errors) != 0 || len(h.sessions) != 0 {
		t.Fatalf("closing=%v checks=%d errors=%v sessions=%d", rt.isClosing(conn), checks, rec.errors, len(h.sessions))
	}
}

func TestSessionHandlerGuardFailureCleansActiveSession(t *testing.T) {
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
	})
	h := NewSessionHandler(rt, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return recvThenClose()
	})

	const conn = Conn(212)
	rt.openConn(conn)
	rt.closeStarter = func(Conn) error { return nil }
	h.HandleAccept(context.Background(), conn, 7)
	if _, ok := h.sessions[conn]; !ok {
		t.Fatal("session should be tracked before guard failure")
	}

	h.guard = expr.False[ConnContext]().Predicate()
	h.HandleData(context.Background(), conn, []byte("payload"))

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("guard failure should discard and remove the active session")
	}
	if len(rec.errors) != 1 {
		t.Fatalf("errors = %v, want one guard violation", rec.errors)
	}
	gv, ok := rec.errors[0].(*GuardViolation)
	if !ok || gv.Conn != conn || gv.Failed != "session guard" {
		t.Fatalf("guard error = %#v, want session guard for conn %d", rec.errors[0], conn)
	}
}

func TestSessionHandlerImmediateCompletionLeavesNoSession(t *testing.T) {
	h := NewSessionHandler(nil, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})

	const conn = Conn(213)
	h.HandleAccept(context.Background(), conn, 7)

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("pure session protocol should complete without tracked session state")
	}
}

func TestSessionHandlerHandleWrittenAdvances(t *testing.T) {
	var peer *sess.Endpoint
	h := NewSessionHandler(nil, func(_ Conn, p *sess.Endpoint, _ *Runtime) kont.Eff[struct{}] {
		peer = p
		return recvThenClose()
	})

	const conn = Conn(301)
	h.HandleAccept(context.Background(), conn, 11)
	if ss := h.sessions[conn]; ss == nil || ss.sv.Suspension == nil {
		t.Fatal("session should start suspended")
	}
	if peer == nil {
		t.Fatal("session peer should be available after accept")
	}

	sess.Exec(peer, sess.SendThen([]byte("session"), kont.Pure(struct{}{})))
	h.HandleWritten(context.Background(), conn, len("session"))
	if _, ok := h.sessions[conn]; ok {
		t.Fatal("write progress should complete the ready recv-then-close session")
	}
}

func TestMiddlewareOptions(t *testing.T) {
	var effects []*EffHandler
	var sessions []*sessionHandler
	effOpts := []EffOption{func(h *EffHandler) { effects = append(effects, h) }}
	sessionOpts := []SessionMwOption{func(h *sessionHandler) { sessions = append(sessions, h) }}
	chain := Chain(EffMiddleware(nil, nil, effOpts...), SessionMiddleware(nil, sessionOpts...))
	effOpts[0] = func(*EffHandler) { t.Fatal("replaced effect option") }
	sessionOpts[0] = func(*sessionHandler) { t.Fatal("replaced session option") }
	if len(effects)+len(sessions) != 0 {
		t.Fatal("options ran before installation")
	}
	chain(NoopHandler{})
	chain(NoopHandler{})
	if len(effects) != 2 || effects[0] == effects[1] || len(sessions) != 2 || sessions[0] == sessions[1] {
		t.Fatal("each installation must configure fresh handlers once")
	}
}
