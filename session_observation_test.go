// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex

import (
	"context"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
)

type readHistory struct{ total, updates int }

func (h readHistory) Observe() readHistory { return h }
func (h readHistory) Step(n int) readHistory {
	return readHistory{h.total + n, h.updates + 1}
}

func TestSessionObservation(t *testing.T) {
	for _, mode := range []string{"handler", "middleware"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			const conn = Conn(42)
			var peer *sess.Endpoint
			var history readHistory
			var decision cove.Decision
			var got readHistory
			var messages, checks, replies int
			var carried ConnContext
			check := func(v ConnView[readHistory]) cove.Decision {
				if checks == 0 {
					carried = v.Ctx
				}
				if v.Ctx != carried || v.Ctx.Conn != conn || v.Value != history {
					t.Fatalf("sample = %+v, want %+v at %+v", v, history, carried)
				}
				checks++
				return decision
			}
			role := func(_ Conn, p *sess.Endpoint) kont.Eff[struct{}] {
				peer = p
				return sess.RecvBind(func(request int) kont.Eff[struct{}] {
					messages++
					return kont.Bind(AwaitObservation(&history, check), func(h readHistory) kont.Eff[struct{}] {
						replies++
						got = h
						return sess.SendThen(request+h.total, sess.CloseDone(struct{}{}))
					})
				})
			}
			var h Handler
			if mode == "middleware" {
				next := new(ServeMux)
				next.OnData(func(context.Context, Conn, []byte) { t.Fatal("wake forwarded data") })
				next.OnWritten(func(context.Context, Conn, int) { t.Fatal("wake forwarded a write") })
				h = SessionMiddleware(role)(next)
			} else {
				h = NewSessionHandler(nil, func(c Conn, p *sess.Endpoint, _ *Runtime) kont.Eff[struct{}] {
					return role(c, p)
				})
			}
			h.HandleAccept(ctx, conn, 1)
			defer h.HandleStop(ctx)
			w := h.(SessionWaker)
			if !w.WakeSession(ctx, conn, peer) || messages != 0 || checks != 0 {
				t.Fatal("empty queue made progress")
			}
			_, ask := sess.Step(sess.ExprSendThen(10, sess.ExprRecvBind(sess.ExprCloseDone[int])))
			_, ask, err := sess.Advance(peer, ask)
			if err != nil {
				t.Fatal(err)
			}
			for i, d := range []cove.Decision{cove.Hold, 255, cove.Permit} {
				decision = d
				history = history.Step(i + 1)
				if !w.WakeSession(ctx, conn, peer) || messages != 1 || checks != i+1 {
					t.Fatalf("attempt %d, messages=%d checks=%d", i, messages, checks)
				}
				if d != cove.Permit && replies != 0 {
					t.Fatal("held observation escaped")
				}
			}
			if replies != 1 || got != history || w.WakeSession(ctx, conn, peer) {
				t.Fatalf("replies=%d last=%+v", replies, got)
			}
			var reply int
			for ask != nil {
				reply, ask, err = sess.Advance(peer, ask)
				if err != nil {
					t.Fatal(err)
				}
			}
			if reply != 16 {
				t.Fatal(reply)
			}
		})
	}
}

func TestSessionObservationRetirement(t *testing.T) {
	t.Run("read", func(t *testing.T) { testRetiredDecision(t, false) })
	t.Run("transition", func(t *testing.T) { testRetiredDecision(t, true) })
}

func testRetiredDecision(t *testing.T, transition bool) {
	t.Helper()
	for _, decision := range []cove.Decision{cove.Hold, cove.Permit, cove.Reject} {
		const conn = Conn(70)
		ctx := t.Context()
		var state readHistory
		var peer *sess.Endpoint
		var replace bool
		var reads, replies int
		h := NewSessionHandler(nil, func(c Conn, p *sess.Endpoint, rt *Runtime) kont.Eff[struct{}] {
			peer = p
			check := func(ConnView[readHistory]) cove.Decision {
				reads++
				if !replace {
					return cove.Hold
				}
				replace = false
				if !rt.dispatchActive {
					t.Fatal("wake outside runtime dispatch")
				}
				if err := rt.Close(c); err != nil {
					t.Fatal(err)
				}
				rt.openConn(c)
				rt.handler.HandleAccept(ctx, c, 2)
				return decision
			}
			var read kont.Expr[readHistory]
			if transition {
				read = AwaitTransitionExpr(&state, 1, check)
			} else {
				read = AwaitObservationExpr(&state, check)
			}
			return sess.Reflect(kont.ExprBind(read, func(readHistory) kont.Expr[struct{}] {
				replies++
				return sess.ExprCloseDone(struct{}{})
			}))
		})
		rt := protocolReuseRuntime(h, conn)
		rt.handler.HandleAccept(ctx, conn, 1)
		old := peer
		replace = true
		if !h.WakeSession(ctx, conn, old) || peer == old || replies != 0 || rt.dispatchActive {
			t.Fatalf("replacement during decision %d, replies=%d", decision, replies)
		}
		if state != (readHistory{}) {
			t.Fatalf("retired decision %d published %+v", decision, state)
		}
		if h.WakeSession(ctx, conn, old) || reads != 3 {
			t.Fatalf("stale wake reached replacement, reads=%d", reads)
		}
		if cc, ok := h.ConnCtx(conn); !ok || cc.Listener != 2 || !h.WakeSession(ctx, conn, peer) || reads != 4 {
			t.Fatal("replacement was lost")
		}
		h.HandleStop(ctx)
	}
}

func TestSessionTransitionSharedCredit(t *testing.T) {
	ctx := t.Context()
	var credit readHistory
	var peers [2]*sess.Endpoint
	var grants []Conn
	h := NewSessionHandler(nil, func(c Conn, p *sess.Endpoint, _ *Runtime) kont.Eff[struct{}] {
		peers[c] = p
		spend := AwaitTransition(&credit, -1, func(v ConnView[readHistory]) cove.Decision {
			if v.Ctx.Conn != c || v.Value != credit.Step(-1) {
				t.Fatalf("candidate %+v, current %+v", v, credit)
			}
			if v.Value.total < 0 {
				return cove.Hold
			}
			return cove.Permit
		})
		return kont.Bind(spend, func(next readHistory) kont.Eff[struct{}] {
			if credit != next {
				t.Fatalf("resumed with %+v before publication to %+v", next, credit)
			}
			grants = append(grants, c)
			return recvThenClose()
		})
	})
	defer h.HandleStop(ctx)
	h.HandleAccept(ctx, 0, 1)
	h.HandleAccept(ctx, 1, 1)
	if credit != (readHistory{}) || len(grants) != 0 {
		t.Fatal("insufficient credit changed the history")
	}
	credit = credit.Step(1)
	// Either role can spend the grant. A retry of its next receive and a
	// second role competing for the same grant must both leave it spent.
	for _, c := range []Conn{1, 1, 0} {
		if !h.WakeSession(ctx, c, peers[c]) {
			t.Fatalf("missing session %d", c)
		}
	}
	if credit != (readHistory{0, 2}) || len(grants) != 1 || grants[0] != 1 {
		t.Fatalf("credit=%+v grants=%v", credit, grants)
	}
	credit = credit.Step(2)
	if !h.WakeSession(ctx, 0, peers[0]) || credit != (readHistory{1, 4}) || len(grants) != 2 || grants[1] != 0 {
		t.Fatalf("credit=%+v grants=%v", credit, grants)
	}
}

func TestSessionObservationRejection(t *testing.T) {
	for _, mode := range []string{"handler", "guard", "middleware"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			const conn = Conn(12)
			var peer *sess.Endpoint
			var history readHistory
			var reads int
			allowed := true
			role := func(_ Conn, p *sess.Endpoint) kont.Eff[struct{}] {
				peer = p
				read := AwaitObservation(&history, func(ConnView[readHistory]) cove.Decision {
					reads++
					if reads == 1 {
						return cove.Hold
					}
					return cove.Reject
				})
				return kont.Bind(read, func(readHistory) kont.Eff[struct{}] {
					t.Fatal("rejected read resumed")
					return nil
				})
			}
			rec := new(sessionErrorRecorder)
			var h Handler
			if mode == "middleware" {
				h = SessionMiddleware(role)(NoopHandler{})
			} else {
				h = NewSessionHandler(nil, func(c Conn, p *sess.Endpoint, _ *Runtime) kont.Eff[struct{}] {
					return role(c, p)
				}, WithSessionGuard(func(ConnContext) bool { return allowed }))
			}
			rt := protocolReuseRuntime(CombineHandlers(h, rec), conn)
			rt.handler.HandleAccept(ctx, conn, 1)
			w := h.(SessionWaker)
			if mode == "middleware" {
				rt.handler.HandleWritten(ctx, conn, 1)
			}
			if reads != 1 {
				t.Fatalf("first attempt made %d reads", reads)
			}
			allowed = mode != "guard"
			if !w.WakeSession(ctx, conn, peer) || w.WakeSession(ctx, conn, peer) {
				t.Fatal("expected exactly one turn before rejection")
			}
			_, open := rt.connBufs[conn]
			if mode == "middleware" {
				if !open || len(rec.errors) != 0 || reads != 2 {
					t.Fatalf("middleware open=%t errors=%v reads=%d", open, rec.errors, reads)
				}
				return
			}
			if open || len(rec.errors) != 1 {
				t.Fatalf("handler open=%t errors=%v", open, rec.errors)
			}
			gv, ok := rec.errors[0].(*GuardViolation)
			if !ok || gv.Conn != conn || gv.Failed != "session guard" {
				t.Fatalf("unexpected error: %v", rec.errors[0])
			}
			if allowed && reads != 2 || !allowed && reads != 1 {
				t.Fatalf("allowed=%t reads=%d", allowed, reads)
			}
		})
	}
}

func TestSessionObservationShutdown(t *testing.T) {
	ctx := t.Context()
	var peer, other *sess.Endpoint
	var history readHistory
	var h *SessionHandler
	h = NewSessionHandler(nil, func(c Conn, p *sess.Endpoint, rt *Runtime) kont.Eff[struct{}] {
		if c == 2 {
			other = p
			return recvThenClose()
		}
		peer = p
		read := AwaitObservation(&history, func(v ConnView[readHistory]) cove.Decision {
			if v.Value.updates != 0 {
				if h.WakeSession(ctx, c, p) {
					t.Fatal("reentrant wake reached the running role")
				}
				if !h.WakeSession(ctx, 2, other) || !rt.dispatchActive {
					t.Fatal("nested wake lost the outer dispatch")
				}
				if err := rt.Shutdown(); err != ErrWouldBlock || rt.stopped {
					t.Fatalf("shutdown during a wake = %v, stopped=%t", err, rt.stopped)
				}
				if h.WakeSession(ctx, 2, other) {
					t.Fatal("wake after shutdown request")
				}
			}
			return cove.Hold
		})
		return kont.Then(read, sess.CloseDone(struct{}{}))
	})
	rt := protocolReuseRuntime(h, 1)
	rt.handler.HandleAccept(ctx, 1, 2)
	rt.openConn(2)
	rt.handler.HandleAccept(ctx, 2, 2)
	first := h.sessions[1].sv
	history = history.Step(1)
	if !h.WakeSession(ctx, 1, peer) || !rt.stopComplete || rt.dispatchActive || first.Suspension.TryDiscard() {
		t.Fatal("shutdown failed to retire the parked read after dispatch")
	}
}

func TestSessionObservationHold(t *testing.T) {
	t.Run("read", func(t *testing.T) { testSessionHold(t, false) })
	t.Run("transition", func(t *testing.T) { testSessionHold(t, true) })
}

func testSessionHold(t *testing.T, transition bool) {
	ctx := t.Context()
	var history readHistory
	var peer *sess.Endpoint
	decision := cove.Hold
	h := NewSessionHandler(nil, func(_ Conn, p *sess.Endpoint, _ *Runtime) kont.Eff[struct{}] {
		peer = p
		check := func(ConnView[readHistory]) cove.Decision { return decision }
		if transition {
			return kont.Then(AwaitTransition(&history, 1, check), sess.CloseDone(struct{}{}))
		}
		return kont.Then(AwaitObservation(&history, check), sess.CloseDone(struct{}{}))
	})
	rt := protocolReuseRuntime(h, 1)
	rt.handler.HandleAccept(ctx, 1, 2)
	first := h.sessions[1].sv
	if n := testing.AllocsPerRun(100, func() {
		if !h.WakeSession(ctx, 1, peer) || first != h.sessions[1].sv {
			t.Fatal("hold replaced the pending read")
		}
	}); n != 0 {
		t.Fatalf("held read allocated %v times", n)
	}
	decision = cove.Reject
	if !h.WakeSession(ctx, 1, peer) || h.WakeSession(ctx, 1, peer) || first.Suspension.TryDiscard() {
		t.Fatal("rejection left a live read")
	}
	if history != (readHistory{}) {
		t.Fatalf("hold or rejection published %+v", history)
	}
}

func TestSessionObservationMissingInput(t *testing.T) {
	for _, build := range []func(){
		func() {
			AwaitObservation((*readHistory)(nil), func(ConnView[readHistory]) cove.Decision { return cove.Permit })
		},
		func() { AwaitObservationExpr(new(readHistory), nil) },
		func() { AwaitTransition(new(readHistory), 1, nil) },
		func() {
			AwaitTransitionExpr((*readHistory)(nil), 1, func(ConnView[readHistory]) cove.Decision { return cove.Permit })
		},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted an incomplete observation")
				}
			}()
			build()
		}()
	}
}
