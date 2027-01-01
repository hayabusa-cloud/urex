// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
)

type credits int

func (n credits) Step(delta int) credits { return n + credits(delta) }
func (n credits) Observe() int           { return int(n) }

func TestBufferedAcceptAcrossLiveConnections(t *testing.T) {
	var effects, sessions, initializations int
	peers := make(map[urex.Conn]*sess.Endpoint)
	app := new(urex.CountingHandler)
	track, participants := urex.ConnectionTrackingMiddleware(func(urex.Conn) int {
		initializations++
		return initializations
	})
	roles := urex.SessionMiddleware(func(c urex.Conn, peer *sess.Endpoint) kont.Eff[struct{}] {
		sessions++
		if peers[c] == nil {
			peers[c] = peer
		}
		return sess.RecvBind(func(int) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})(track(app))
	effect := urex.NewEffHandler(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
		effects++
		return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})
	shared := urex.CombineHandlers(roles, effect)

	// The direct path sees A then B before the buffered path delivers A then B.
	var received int
	var first urex.Conn
	buffered := urex.AcceptMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, urex.Listener) {
		var from urex.Listener
		return func(ctx context.Context, c urex.Conn, l urex.Listener) {
			received++
			if received == 1 {
				first, from = c, l
				return
			}
			next.HandleAccept(ctx, first, from)
			next.HandleAccept(ctx, c, l)
		}
	})(shared)
	rt := newLifetimeRuntime(t, urex.CombineHandlers(shared, buffered))
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return received == 1 })
	if _, ok := participants.Remove(first); !ok {
		t.Fatal("missing first participant")
	}
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return received == 2 })

	if effects != 2 || sessions != 2 || initializations != 2 || app.Accepted != 4 {
		t.Errorf("effects=%d sessions=%d initializations=%d forwarded=%d", effects, sessions, initializations, app.Accepted)
	}
	if _, ok := participants.Get(first); ok || participants.Len() != 1 {
		t.Error("buffered accept changed participant membership")
	}
	for c, peer := range peers {
		if !roles.(urex.SessionWaker).WakeSession(t.Context(), c, peer) {
			t.Errorf("connection %d lost its original session peer", c)
		}
	}
}

func TestBufferedAcceptAfterProtocolRegistration(t *testing.T) {
	direct, target := new(urex.ServeMux), new(urex.ServeMux)
	var flush func()
	buffered := urex.AcceptMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, urex.Listener) {
		return func(ctx context.Context, c urex.Conn, l urex.Listener) {
			flush = func() { next.HandleAccept(ctx, c, l) }
		}
	})(target)
	rt := newLifetimeRuntime(t, urex.CombineHandlers(direct, buffered))
	var conn urex.Conn
	var first *sess.Endpoint
	var sessions, effects int
	role := urex.NewSessionHandler(rt, func(c urex.Conn, peer *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
		sessions++
		if first == nil {
			conn, first = c, peer
		}
		return sess.RecvBind(func(int) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})
	effect := urex.NewEffHandler(rt, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
		effects++
		return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})
	// Only the callbacks are registered when the two protocols park.
	direct.OnAccept(role.HandleAccept)
	direct.OnAccept(effect.HandleAccept)
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return flush != nil })
	if _, ok := effect.ConnCtx(conn); !ok || !role.WakeSession(t.Context(), conn, first) {
		t.Fatal("expected both protocols to be waiting before registration")
	}

	target.Handle(role)
	target.Handle(effect)
	flush()
	if sessions != 1 || effects != 1 {
		t.Errorf("session starts=%d effect starts=%d, want one each", sessions, effects)
	}
	if !role.WakeSession(t.Context(), conn, first) {
		t.Error("buffered accept replaced the original session peer")
	}
}

func TestEffHandlerBindsBetweenAcceptPaths(t *testing.T) {
	direct, target := new(urex.ServeMux), new(urex.ServeMux)
	var h *urex.EffHandler
	var lastOwner *urex.Runtime
	h = urex.NewEffHandler(nil, func(c urex.Conn, owner *urex.Runtime) kont.Eff[struct{}] {
		lastOwner = owner
		if owner == nil {
			target.Handle(h)
		}
		return urex.PerformClose(c)
	})
	// The direct call starts unbound. Only the second path owns the connection.
	direct.OnAccept(h.HandleAccept)
	app := new(urex.CountingHandler)
	rt := newLifetimeRuntime(t, urex.CombineHandlers(direct, target, app))
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return app.Disconnected == 1 })
	if lastOwner != rt {
		t.Fatal("standalone accept closed the connection before runtime dispatch")
	}
}

func TestProtocolBindingRetiresStandaloneRoles(t *testing.T) {
	direct, target := new(urex.ServeMux), new(urex.ServeMux)
	effect := urex.NewEffHandler(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
		return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
	})
	var balance credits
	var role *urex.SessionHandler
	role = urex.NewSessionHandler(nil, func(c urex.Conn, _ *sess.Endpoint, owner *urex.Runtime) kont.Eff[struct{}] {
		spend := urex.AwaitTransition(&balance, 1, func(urex.ConnView[int]) cove.Decision {
			if owner == nil {
				// Binding ends both the parked receive and this decision.
				target.Handle(urex.CombineHandlers(effect, role))
				if _, ok := effect.ConnCtx(c); ok {
					t.Error("runtime inherited a standalone receive")
				}
			}
			return cove.Permit
		})
		return kont.Then(spend, kont.Pure(struct{}{}))
	})
	direct.OnAccept(effect.HandleAccept)
	direct.OnAccept(role.HandleAccept)
	app := new(urex.CountingHandler)
	rt := newLifetimeRuntime(t, urex.CombineHandlers(direct, target, app))
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return app.Disconnected == 1 })
	if balance != 1 {
		t.Fatalf("balance = %d, want one update from the runtime session", balance)
	}
}

func TestProtocolPolicyStop(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
	}{{"deadline", urex.ErrDeadline}, {"send", urex.ErrPolicyGuard}} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := urex.NewPolicy(urex.PolicyOptions[int]{
				Residents: 1, Inbound: 1, MaxExpired: 1,
				Rules: []urex.PolicyRule[int]{{At: urex.SendFrontier, Check: func(urex.PolicyView[int]) bool { return false }}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var conn urex.Conn
			var peer *sess.Endpoint
			var balance credits
			var stopped, received, closed bool
			var checks int
			guard := func(urex.ConnContext) bool {
				if stopped {
					t.Error("ran a reply guard after policy stop")
				}
				return true
			}
			next := new(urex.CountingHandler)
			session := urex.SessionMiddleware(func(c urex.Conn, q *sess.Endpoint) kont.Eff[struct{}] {
				conn, peer = c, q
				wait := urex.AwaitTransition(&balance, 1, func(urex.ConnView[int]) cove.Decision {
					checks++
					if stopped {
						return cove.Permit
					}
					return cove.Hold
				})
				return kont.Then(wait, sess.CloseDone(struct{}{}))
			}, urex.WithSessionMwGuard(guard))(next)
			effect := urex.EffMiddleware(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
				return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] {
					received = true
					return kont.Pure(struct{}{})
				})
			}, urex.WithEffGuard(guard))(next)
			waker := session.(urex.SessionWaker)
			mux := new(urex.ServeMux)
			var listener urex.Listener
			mux.OnAccept(func(_ context.Context, _ urex.Conn, l urex.Listener) { listener = l })
			mux.HandleAny(session)
			mux.HandleAny(effect)
			rt := policyRuntime(t, p, mux, true)

			// These receivers have the runtime but only see their first
			// accept when the error callback flushes it.
			directEffect := urex.NewEffHandler(rt, func(urex.Conn, *urex.Runtime) kont.Eff[struct{}] {
				t.Error("started an effect after policy stop")
				return kont.Pure(struct{}{})
			})
			directSession := urex.NewSessionHandler(rt, func(urex.Conn, *sess.Endpoint, *urex.Runtime) kont.Eff[struct{}] {
				t.Error("started a session after policy stop")
				return kont.Pure(struct{}{})
			})
			mux.OnError(func(ctx context.Context, cause error) {
				if cause != tc.cause {
					t.Errorf("unexpected error %v", cause)
					return
				}
				stopped = true
				if _, live := rt.Endpoint(conn); live || next.Disconnected != 0 {
					t.Fatal("expected policy stop before disconnect")
				}
				if waker.WakeSession(ctx, conn, peer) {
					t.Error("woke a stopped session")
				}
				// A wrapper can flush buffered callbacks during notification.
				for _, h := range []urex.Handler{session, effect, directEffect, directSession} {
					h.HandleAccept(ctx, conn, listener)
					h.HandleData(ctx, conn, []byte("pending"))
					h.HandleWritten(ctx, conn, 1)
				}
				if next.Accepted != 2 {
					t.Errorf("forwarded %d accepts, want only the two live paths", next.Accepted)
				}
			})
			mux.OnClose(func(context.Context, int32) { closed = true })
			lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return peer != nil })
			e, live := rt.Endpoint(conn)
			if !live || !waker.WakeSession(t.Context(), conn, peer) || checks != 1 {
				t.Fatal("session did not park on the live admission")
			}
			if tc.cause == urex.ErrDeadline {
				if err := p.Deadline(e, time.Now().Add(-time.Second)); err != nil {
					t.Fatal(err)
				}
			} else if err := rt.Send(conn, []byte("send")); err != tc.cause {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return closed })
			if !stopped || checks != 1 || balance != 0 || received || next.Received != 0 || next.Sent != 0 || next.Disconnected != 2 {
				t.Fatalf("stopped=%v checks=%d balance=%d received=%v downstream=%+v", stopped, checks, balance, received, next)
			}
		})
	}
}

func TestSessionRetirementDuringDecision(t *testing.T) {
	for _, mode := range []string{"handler", "middleware"} {
		for _, action := range []string{"permit", "hold", "stop", "resume"} {
			t.Run(mode+"/"+action, func(t *testing.T) {
				ctx := t.Context()
				const conn urex.Conn = 0
				var h urex.Handler
				var peer *sess.Endpoint
				var balance credits
				var ready, resumed bool
				replace := func() {
					h.HandleDisconnect(ctx, conn)
					h.HandleAccept(ctx, conn, 2)
				}
				wait := func() kont.Eff[struct{}] {
					return sess.RecvBind(func(int) kont.Eff[struct{}] { return sess.CloseDone(struct{}{}) })
				}
				role := func(_ urex.Conn, p *sess.Endpoint) kont.Eff[struct{}] {
					peer = p
					if ready {
						return wait()
					}
					spend := urex.AwaitTransition(&balance, 1, func(urex.ConnView[int]) cove.Decision {
						if !ready {
							return cove.Hold
						}
						if h.(urex.SessionWaker).WakeSession(ctx, conn, p) {
							t.Fatal("reentered running session")
						}
						switch action {
						case "stop":
							h.HandleStop(ctx)
						case "permit", "hold":
							replace()
							if action == "hold" {
								return cove.Hold
							}
						}
						return cove.Permit
					})
					return kont.Bind(spend, func(int) kont.Eff[struct{}] {
						resumed = true
						if action == "resume" {
							replace()
						}
						return wait()
					})
				}
				if mode == "handler" {
					h = urex.NewSessionHandler(nil, func(c urex.Conn, p *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
						return role(c, p)
					})
				} else {
					h = urex.SessionMiddleware(role)(urex.NoopHandler{})
				}
				defer h.HandleStop(ctx)
				h.HandleAccept(ctx, conn, 1)
				old := peer
				ready = true
				w := h.(urex.SessionWaker)
				if !w.WakeSession(ctx, conn, old) {
					t.Fatal("initial role not parked")
				}
				want := credits(0)
				if action == "resume" {
					want = 1
				}
				if balance != want || resumed != (action == "resume") {
					t.Fatalf("balance=%d resumed=%t on %s", balance, resumed, action)
				}
				if w.WakeSession(ctx, conn, old) {
					t.Fatal("retired peer remained wakeable")
				}
				if action != "stop" && (peer == old || !w.WakeSession(ctx, conn, peer)) {
					t.Fatal("replacement lost its receive")
				}
			})
		}
	}
}

func TestProtocolRetirementInFactory(t *testing.T) {
	for _, mode := range []string{"session", "effect", "session-middleware", "effect-middleware"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var h urex.Handler
			next := new(urex.CountingHandler)
			factory := func(c urex.Conn) kont.Eff[struct{}] {
				h.HandleDisconnect(ctx, c)
				return kont.Bind(kont.Pure(c), func(urex.Conn) kont.Eff[struct{}] {
					t.Fatal("evaluated the role after disconnect")
					return nil
				})
			}
			effect := func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] { return factory(c) }
			switch mode {
			case "session":
				h = urex.NewSessionHandler(nil, func(c urex.Conn, _ *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
					return factory(c)
				})
			case "effect":
				h = urex.NewEffHandler(nil, effect)
			case "session-middleware":
				h = urex.SessionMiddleware(func(c urex.Conn, _ *sess.Endpoint) kont.Eff[struct{}] {
					return factory(c)
				})(next)
			case "effect-middleware":
				h = urex.EffMiddleware(nil, effect)(next)
			}
			h.HandleAccept(ctx, 1, 2)
			if next.Accepted != 0 {
				t.Fatal("forwarded a retired accept")
			}
		})
	}
}

func TestProtocolMiddlewareDataLifetime(t *testing.T) {
	for _, mode := range []string{"session", "effect"} {
		for _, action := range []string{"finish", "deny", "disconnect", "stop"} {
			t.Run(mode+"/"+action, func(t *testing.T) {
				ctx := t.Context()
				const conn urex.Conn = 1
				next := new(urex.CountingHandler)
				var h urex.Handler
				var ready, resumed bool
				guard := func(urex.ConnContext) bool { return !ready || action != "deny" }
				finish := func() kont.Eff[struct{}] {
					resumed = true
					switch action {
					case "disconnect":
						h.HandleDisconnect(ctx, conn)
					case "stop":
						h.HandleStop(ctx)
					}
					return kont.Pure(struct{}{})
				}
				if mode == "session" {
					h = urex.SessionMiddleware(func(_ urex.Conn, p *sess.Endpoint) kont.Eff[struct{}] {
						sess.Exec(p, sess.SendThen(1, kont.Pure(struct{}{})))
						return sess.RecvBind(func(int) kont.Eff[struct{}] { return finish() })
					}, urex.WithSessionMwGuard(guard))(next)
				} else {
					h = urex.EffMiddleware(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
						return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] { return finish() })
					}, urex.WithEffGuard(guard))(next)
				}
				h.HandleAccept(ctx, conn, 2)
				ready = true
				h.HandleData(ctx, conn, []byte("x"))
				forward := action == "finish" || action == "deny"
				if next.Accepted != 1 || (next.Received == 1) != forward || resumed != (action != "deny") {
					t.Fatalf("downstream=%+v resumed=%t", next, resumed)
				}
			})
		}
	}
}

func TestEffHandlerRetirementDuringReceive(t *testing.T) {
	ctx := t.Context()
	const conn urex.Conn = 9
	var h *urex.EffHandler
	var starts int
	var got string
	h = urex.NewEffHandler(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
		starts++
		if starts > 1 {
			return urex.RecvBind(c, func(b []byte) kont.Eff[struct{}] {
				got = string(b)
				return kont.Pure(struct{}{})
			})
		}
		return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] {
			h.HandleDisconnect(ctx, c)
			h.HandleAccept(ctx, c, 2)
			return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] {
				t.Fatal("retired receive replaced the new role")
				return nil
			})
		})
	})
	h.HandleAccept(ctx, conn, 1)
	h.HandleData(ctx, conn, []byte("old"))
	h.HandleData(ctx, conn, []byte("new"))
	if _, pending := h.ConnCtx(conn); pending || got != "new" || starts != 2 {
		t.Fatalf("pending=%t got=%q starts=%d", pending, got, starts)
	}
}

func TestEffHandlerCloseDuringReceive(t *testing.T) {
	for _, phase := range []string{"guard", "continuation"} {
		t.Run(phase, func(t *testing.T) {
			mux := new(urex.ServeMux)
			rt := newLifetimeRuntime(t, mux)
			var conn urex.Conn
			var closed, resumed bool
			closeConn := func(c urex.Conn) {
				if err := rt.Close(c); err != nil {
					t.Error(err)
				}
				conn, closed = c, true
			}
			var h *urex.EffHandler
			h = urex.NewEffHandler(rt, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
				return urex.RecvBind(c, func([]byte) kont.Eff[struct{}] {
					resumed = true
					if phase == "continuation" {
						closeConn(c)
					}
					return kont.Then(urex.PerformRecv(c), kont.Pure(struct{}{}))
				})
			}, urex.WithEffGuard(func(cc urex.ConnContext) bool {
				if _, waiting := h.ConnCtx(cc.Conn); waiting && phase == "guard" {
					closeConn(cc.Conn)
				}
				return true
			}))
			// Register only the callbacks. Disconnect cannot remove the wait
			// for the handler, so it must notice that its admission ended.
			mux.OnAccept(h.HandleAccept)
			mux.OnData(h.HandleData)
			client := lifetimeClient(t, rt)
			if _, err := client.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return closed })
			if resumed != (phase == "continuation") {
				t.Fatalf("receive resumed=%t after close in %s", resumed, phase)
			}
			if _, waiting := h.ConnCtx(conn); waiting {
				t.Fatal("left a receive parked after close")
			}
		})
	}
}
