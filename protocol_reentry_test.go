// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
)

type credits int

func (n credits) Step(delta int) credits { return n + credits(delta) }
func (n credits) Observe() int           { return int(n) }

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
