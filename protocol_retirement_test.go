// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"testing"

	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
)

func suppressProtocolRetirement(h urex.Handler) urex.Handler {
	return urex.StopMiddleware(func(urex.Handler) func(context.Context) {
		return func(context.Context) {}
	})(suppressMiddlewareRetirement(h))
}

func TestProtocolRetiresWithoutNotifications(t *testing.T) {
	for _, kind := range []string{"effect", "session"} {
		for _, mode := range []string{"close", "peer-eof", "shutdown"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				var h urex.Handler
				var lookup func(urex.Conn) (urex.ConnContext, bool)
				resumed := false
				if kind == "effect" {
					eff := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
						return urex.RecvBind(conn, nil, func([]byte) kont.Eff[struct{}] {
							resumed = true
							return kont.Pure(struct{}{})
						})
					})
					h, lookup = eff, eff.ConnCtx
				} else {
					session := urex.NewSessionHandler(nil, func(urex.Conn, *sess.Endpoint, *urex.Runtime) kont.Eff[struct{}] {
						return sess.RecvBind(func(int) kont.Eff[struct{}] {
							resumed = true
							return kont.Pure(struct{}{})
						})
					})
					h, lookup = session, session.ConnCtx
				}
				var conn urex.Conn
				accepted, retired := false, false
				events := new(urex.ServeMux)
				events.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
					conn, accepted = c, true
				})
				events.OnClose(func(_ context.Context, fd int32) { retired = urex.Conn(fd) == conn })
				rt := newLifetimeRuntime(t, urex.CombineHandlers(events, suppressProtocolRetirement(h)))
				client := lifetimeClient(t, rt)
				pollLifetimeUntil(t, rt, func() bool { return accepted })
				if _, ok := lookup(conn); !ok {
					t.Fatal("protocol did not suspend")
				}
				switch mode {
				case "close":
					if err := rt.Close(conn); err != nil {
						t.Fatal(err)
					}
				case "peer-eof":
					if err := client.Close(); err != nil {
						t.Fatal(err)
					}
				case "shutdown":
					if err := rt.Shutdown(); err != nil {
						t.Fatal(err)
					}
				}
				if mode != "shutdown" {
					pollLifetimeUntil(t, rt, func() bool { return retired })
				}
				if _, ok := lookup(conn); ok {
					t.Fatal("closed connection retained a suspended protocol")
				}
				if resumed {
					t.Fatal("discarded protocol was resumed")
				}
			})
		}
	}
}

func TestSuppressedWrittenRetiresOnlyEffectSend(t *testing.T) {
	var rt *urex.Runtime
	var conn urex.Conn
	writes, resumed, disconnected := 0, false, false
	eff := urex.NewEffHandler(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
		conn = c
		if err := rt.Send(c, []byte("public")); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
			t.Fatal(err)
		}
		return kont.Bind(urex.PerformSend(c, []byte("effect")), func(int) kont.Eff[struct{}] {
			resumed = true
			return urex.PerformClose(c)
		})
	})
	drop := urex.WrittenMiddleware(func(urex.Handler) func(context.Context, urex.Conn, int) {
		return func(context.Context, urex.Conn, int) { writes++ }
	})
	events := new(urex.ServeMux)
	events.OnDisconnect(func(_ context.Context, c urex.Conn) {
		disconnected = c == conn
		if _, pending := eff.ConnCtx(c); pending {
			t.Error("suppressed effect wait was still live at disconnect")
		}
	})
	rt = newLifetimeRuntime(t, urex.CombineHandlers(drop(suppressProtocolRetirement(eff)), events))
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return writes == 2 || disconnected })
	if writes != 2 || resumed || !disconnected {
		t.Fatalf("written=%d resumed=%t disconnected=%t, want two writes then retirement", writes, resumed, disconnected)
	}
}

func TestSuppressedCloseDiscardsEffectWaiter(t *testing.T) {
	var conn urex.Conn
	retired, resumed := false, false
	eff := urex.NewEffHandler(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
		conn = c
		return kont.Bind(urex.PerformClose(c), func(struct{}) kont.Eff[struct{}] {
			resumed = true
			return kont.Pure(struct{}{})
		})
	})
	events := new(urex.ServeMux)
	events.OnClose(func(_ context.Context, fd int32) { retired = urex.Conn(fd) == conn })
	rt := newLifetimeRuntime(t, urex.CombineHandlers(events, suppressProtocolRetirement(eff)))
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return retired })
	if _, ok := eff.ConnCtx(conn); ok {
		t.Fatal("suppressed Close retained its suspended waiter")
	}
	if resumed {
		t.Fatal("suppressed Close synthesized a successful resumption")
	}
}

func TestEffectCloseRetiresAfterPendingSend(t *testing.T) {
	for _, delivery := range []string{"delivered", "suppressed"} {
		t.Run(delivery, func(t *testing.T) {
			var conn urex.Conn
			var rt *urex.Runtime
			retired, resumed, written := false, 0, 0
			eff := urex.NewEffHandler(nil, func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
				return kont.Bind(urex.PerformClose(c), func(struct{}) kont.Eff[struct{}] {
					resumed++
					return kont.Pure(struct{}{})
				})
			})
			events := new(urex.ServeMux)
			events.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
				conn = c
				// The first send has a target CQE; the second remains queued.
				for _, data := range []string{"in flight", "queued"} {
					if err := rt.Send(c, []byte(data)); err != nil {
						t.Fatal(err)
					}
				}
			})
			events.OnWritten(func(context.Context, urex.Conn, int) { written++ })
			events.OnClose(func(_ context.Context, fd int32) { retired = urex.Conn(fd) == conn })
			var protocol urex.Handler = eff
			if delivery == "suppressed" {
				protocol = suppressProtocolRetirement(eff)
			}
			rt = newLifetimeRuntime(t, urex.CombineHandlers(events, protocol))
			_ = lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return retired })
			if _, ok := eff.ConnCtx(conn); ok {
				t.Fatal("send settlement lost the identity needed to retire the close waiter")
			}
			wantResumed := 0
			if delivery == "delivered" {
				wantResumed = 1
			}
			if resumed != wantResumed || written != 0 {
				t.Fatalf("resumed=%d written=%d, want %d and 0", resumed, written, wantResumed)
			}
			if err := rt.Send(conn, []byte("retired")); !errors.Is(err, urex.ErrClosed) {
				t.Fatalf("Send after retirement = %v, want ErrClosed", err)
			}
		})
	}
}
