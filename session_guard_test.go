// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
)

func guardedSession(mode string, protocol func(urex.Conn, *sess.Endpoint) kont.Eff[struct{}], guard urex.ConnRequirement, next urex.Handler) urex.Handler {
	switch mode {
	case "handler", "handler-expr":
		opt := urex.WithSessionGuard(guard)
		if mode == "handler-expr" {
			opt = urex.WithSessionGuardExpr(cove.ReifyReq(guard))
		}
		return urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
			return protocol(conn, peer)
		}, opt)
	default:
		opt := urex.WithSessionMwGuard(guard)
		if mode == "middleware-expr" {
			opt = urex.WithSessionMwGuardExpr(cove.ReifyReq(guard))
		}
		return urex.SessionMiddleware(protocol, opt)(next)
	}
}

func TestSessionGuardEveryResumption(t *testing.T) {
	for _, mode := range []string{"handler", "handler-expr", "middleware", "middleware-expr"} {
		for _, event := range []string{"accept", "data", "written"} {
			for _, policy := range []string{"allow", "deny", "revoke"} {
				t.Run(mode+"/"+event+"/"+policy, func(t *testing.T) {
					allowed := policy != "deny"
					first, second := 0, 0
					var peer *sess.Endpoint
					queue := func() {
						sess.Exec(peer, sess.SendThen(1, sess.SendThen(2, kont.Pure(struct{}{}))))
					}
					h := guardedSession(mode, func(_ urex.Conn, p *sess.Endpoint) kont.Eff[struct{}] {
						peer = p
						if event == "accept" {
							queue()
						}
						return sess.RecvBind(func(int) kont.Eff[struct{}] {
							first++
							if policy == "revoke" {
								allowed = false
							}
							return sess.RecvBind(func(int) kont.Eff[struct{}] {
								second++
								return kont.Pure(struct{}{})
							})
						})
					}, func(urex.ConnContext) bool { return allowed }, urex.NoopHandler{})
					ctx := context.Background()
					h.HandleAccept(ctx, 42, 1)
					if event != "accept" {
						queue()
					}
					if event == "written" {
						h.HandleWritten(ctx, 42, 1)
					} else {
						h.HandleData(ctx, 42, []byte("advance"))
					}
					wantFirst, wantSecond := 1, 1
					if policy == "deny" {
						wantFirst, wantSecond = 0, 0
					} else if policy == "revoke" {
						wantSecond = 0
					}
					// Re-enabling the guard must not resurrect a discarded session.
					allowed = true
					h.HandleWritten(ctx, 42, 1)
					h.HandleStop(ctx)
					if first != wantFirst || second != wantSecond {
						t.Fatalf("resumptions = (%d, %d), want (%d, %d)", first, second, wantFirst, wantSecond)
					}
				})
			}
		}
	}
}

func TestSessionGuardBlockedContext(t *testing.T) {
	for _, mode := range []string{"handler", "middleware"} {
		t.Run(mode, func(t *testing.T) {
			var peer *sess.Endpoint
			var observed []urex.ConnContext
			resumed := 0
			allowed := true
			h := guardedSession(mode, func(_ urex.Conn, p *sess.Endpoint) kont.Eff[struct{}] {
				peer = p
				return sess.RecvBind(func(int) kont.Eff[struct{}] {
					resumed++
					return sess.RecvBind(func(int) kont.Eff[struct{}] {
						resumed++
						return kont.Pure(struct{}{})
					})
				})
			}, func(ctx urex.ConnContext) bool {
				observed = append(observed, ctx)
				return allowed
			}, urex.NoopHandler{})
			ctx := context.Background()
			h.HandleAccept(ctx, 42, 1)
			initial := observed[0]
			observed = nil
			h.HandleData(ctx, 42, nil)
			h.HandleWritten(ctx, 42, 1)
			if len(observed) != 2 || observed[0] != initial || observed[1] != initial {
				t.Fatalf("blocked attempts changed context: %v; initial %v", observed, initial)
			}
			sess.Exec(peer, sess.SendThen(1, kont.Pure(struct{}{})))
			observed = nil
			h.HandleData(ctx, 42, []byte("advance"))
			if len(observed) != 2 || observed[0] != initial || !observed[1].LastDataAt.After(initial.LastDataAt) {
				t.Fatalf("successor guard did not observe data progress: %v; initial %v", observed, initial)
			}
			successor := observed[1]
			observed = nil
			allowed = false
			sess.Exec(peer, sess.SendThen(2, kont.Pure(struct{}{})))
			h.HandleWritten(ctx, 42, 1)
			if resumed != 1 || len(observed) != 1 || observed[0] != successor {
				t.Fatalf("blocked retry ignored guard or context: resumed=%d, contexts=%v", resumed, observed)
			}
			h.HandleStop(ctx)
		})
	}
}

func TestSessionGuardRejectionPolicy(t *testing.T) {
	for _, mode := range []string{"handler-accept", "handler-data", "middleware"} {
		t.Run(mode, func(t *testing.T) {
			var conn urex.Conn
			var peer *sess.Endpoint
			allowed := true
			first, second, violations, disconnected, forwarded := 0, 0, 0, 0, 0
			rec := new(urex.ServeMux)
			rec.OnError(func(_ context.Context, err error) {
				var guard *urex.GuardViolation
				if !errors.As(err, &guard) || guard.Conn != conn {
					t.Errorf("unexpected error: %v", err)
					return
				}
				want := "session guard"
				if mode == "handler-accept" {
					want = "session accept guard"
				}
				if guard.Failed != want {
					t.Errorf("guard label = %q, want %q", guard.Failed, want)
				}
				violations++
			})
			rec.OnDisconnect(func(context.Context, urex.Conn) { disconnected++ })
			rec.OnData(func(context.Context, urex.Conn, []byte) { forwarded++ })
			queue := func() {
				sess.Exec(peer, sess.SendThen(1, sess.SendThen(2, kont.Pure(struct{}{}))))
			}
			kind := "handler"
			if mode == "middleware" {
				kind = mode
			}
			h := guardedSession(kind, func(c urex.Conn, p *sess.Endpoint) kont.Eff[struct{}] {
				conn, peer = c, p
				if mode == "handler-accept" {
					queue()
				}
				return sess.RecvBind(func(int) kont.Eff[struct{}] {
					first++
					allowed = false
					return sess.RecvBind(func(int) kont.Eff[struct{}] {
						second++
						return kont.Pure(struct{}{})
					})
				})
			}, func(urex.ConnContext) bool { return allowed }, rec)
			if mode != "middleware" {
				h = urex.CombineHandlers(h, rec)
			}
			rt := newLifetimeRuntime(t, h)
			client := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return peer != nil })
			if mode != "handler-accept" {
				queue()
				if _, err := client.Write([]byte("advance")); err != nil {
					t.Fatal(err)
				}
				pollLifetimeUntil(t, rt, func() bool { return first != 0 })
			}
			if first != 1 || second != 0 {
				t.Fatalf("resumptions = (%d, %d), want (1, 0)", first, second)
			}
			if mode == "middleware" {
				if violations != 0 || disconnected != 0 || forwarded != 1 {
					t.Fatalf("middleware policy: violations=%d disconnects=%d forwarded=%d", violations, disconnected, forwarded)
				}
				if err := rt.Send(conn, []byte("live")); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
					t.Fatalf("middleware rejected the connection: %v", err)
				}
			} else if violations != 1 || disconnected != 1 || forwarded != 0 {
				t.Fatalf("handler policy: violations=%d disconnects=%d forwarded=%d", violations, disconnected, forwarded)
			}
		})
	}
}

func TestSessionGuardReentryPreservesReplacement(t *testing.T) {
	for _, mode := range []string{"handler-error", "handler-guard", "middleware-guard"} {
		t.Run(mode, func(t *testing.T) {
			peer := lifetimePeer(t)
			var rt *urex.Runtime
			var replacement urex.Conn
			first, second, forwarded := 0, 0, 0
			replaced := false
			replace := func(conn urex.Conn) {
				replacement = replaceLifetimeConn(t, rt, conn, peer)
				replaced = true
			}
			rec := new(urex.ServeMux)
			rec.OnData(func(context.Context, urex.Conn, []byte) { forwarded++ })
			rec.OnError(func(_ context.Context, err error) {
				var guard *urex.GuardViolation
				if !errors.As(err, &guard) || mode != "handler-error" {
					t.Errorf("unexpected error: %v", err)
					return
				}
				replace(guard.Conn)
			})
			kind := "handler"
			if mode == "middleware-guard" {
				kind = "middleware"
			}
			h := guardedSession(kind, func(_ urex.Conn, p *sess.Endpoint) kont.Eff[struct{}] {
				sess.Exec(p, sess.SendThen(1, sess.SendThen(2, kont.Pure(struct{}{}))))
				return sess.RecvBind(func(int) kont.Eff[struct{}] {
					first++
					return sess.RecvBind(func(int) kont.Eff[struct{}] {
						second++
						return kont.Pure(struct{}{})
					})
				})
			}, func(ctx urex.ConnContext) bool {
				if first == 0 {
					return true
				}
				if mode == "handler-error" {
					return false
				}
				replace(ctx.Conn)
				return true
			}, rec)
			if kind == "handler" {
				h = urex.CombineHandlers(h, rec)
			}
			rt = newLifetimeRuntime(t, h)
			client := lifetimeClient(t, rt)
			if kind == "middleware" {
				if _, err := client.Write([]byte("advance")); err != nil {
					t.Fatal(err)
				}
			}
			pollLifetimeUntil(t, rt, func() bool { return replaced })
			if first != 1 || second != 0 || forwarded != 0 {
				t.Fatalf("stale dispatch: first=%d second=%d forwarded=%d", first, second, forwarded)
			}
			requireLiveReplacement(t, rt, replacement)
		})
	}
}

func TestSessionYieldPreservesReplacement(t *testing.T) {
	for _, kind := range []string{"handler", "middleware"} {
		for _, phase := range []string{"accept", "resume"} {
			t.Run(kind+"/"+phase, func(t *testing.T) {
				listener := lifetimePeer(t)
				var rt *urex.Runtime
				var peer *sess.Endpoint
				var replacement urex.Conn
				replaced := false
				rec := new(urex.ServeMux)
				rec.OnError(func(_ context.Context, err error) { t.Errorf("unexpected error: %v", err) })
				rec.OnAccept(func(context.Context, urex.Conn, urex.Listener) {
					if replaced {
						t.Error("forwarded retired accept")
					}
				})
				rec.OnData(func(context.Context, urex.Conn, []byte) { t.Error("forwarded retired data") })
				h := guardedSession(kind, func(c urex.Conn, p *sess.Endpoint) kont.Eff[struct{}] {
					peer = p
					replace := func() kont.Eff[struct{}] {
						replacement = replaceLifetimeConn(t, rt, c, listener)
						replaced = true
						return sess.RecvBind(func(int) kont.Eff[struct{}] {
							t.Error("resumed retired session")
							return kont.Pure(struct{}{})
						})
					}
					if phase == "accept" {
						return replace()
					}
					return sess.RecvBind(func(int) kont.Eff[struct{}] { return replace() })
				}, func(urex.ConnContext) bool {
					if replaced {
						t.Error("old guard observed the replacement")
					}
					return true
				}, rec)
				if kind == "handler" {
					h = urex.CombineHandlers(h, rec)
				}
				rt = newLifetimeRuntime(t, h)
				client := lifetimeClient(t, rt)
				if phase == "resume" {
					pollLifetimeUntil(t, rt, func() bool { return peer != nil })
					sess.Exec(peer, sess.SendThen(1, sess.SendThen(2, kont.Pure(struct{}{}))))
					if _, err := client.Write([]byte("advance")); err != nil {
						t.Fatal(err)
					}
				}
				pollLifetimeUntil(t, rt, func() bool { return replaced })
				requireLiveReplacement(t, rt, replacement)
			})
		}
	}
}

func TestSessionGuardBlockedAdvanceAllocs(t *testing.T) {
	for _, mode := range []string{"handler", "middleware"} {
		t.Run(mode, func(t *testing.T) {
			h := guardedSession(mode, func(urex.Conn, *sess.Endpoint) kont.Eff[struct{}] {
				return sess.RecvBind(func(int) kont.Eff[struct{}] { return kont.Pure(struct{}{}) })
			}, func(urex.ConnContext) bool { return true }, urex.NoopHandler{})
			ctx := context.Background()
			h.HandleAccept(ctx, 42, 1)
			allocs := testing.AllocsPerRun(100, func() { h.HandleWritten(ctx, 42, 1) })
			h.HandleStop(ctx)
			if allocs != 0 {
				t.Fatalf("blocked guarded advance allocated %g times, want zero", allocs)
			}
		})
	}
}
