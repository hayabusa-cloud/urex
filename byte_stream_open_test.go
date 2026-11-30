// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

type streamOpenFinalizer struct {
	urex.Handler
	finalized int
}

func (h *streamOpenFinalizer) RuntimeChildren() []any { return []any{h.Handler} }
func (h *streamOpenFinalizer) FinalizeConn(urex.Conn) { h.finalized++ }

func TestByteStreamOpenBeforeInput(t *testing.T) {
	for _, direction := range []string{"inbound", "outbound"} {
		for _, observer := range []bool{false, true} {
			name := direction + "/suppressed"
			if observer {
				name = direction + "/observed"
			}
			t.Run(name, func(t *testing.T) {
				var endpoint urex.Endpoint
				var admission urex.Admission
				opens, handlers, bytes := 0, 0, 0
				serviced := false
				driver, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
					if stopping {
						return urex.DriverState{Retired: true}
					}
					serviced = opens == 1
					return urex.DriverState{}
				}})
				if err != nil {
					t.Fatal(err)
				}
				mux := new(urex.ServeMux)
				mux.OnAccept(func(context.Context, urex.Conn, urex.Listener) { handlers++ })
				mux.OnConnect(func(context.Context, urex.Conn) { handlers++ })
				var h urex.Handler = mux
				if !observer {
					h = urex.AcceptMiddleware(func(urex.Handler) func(context.Context, urex.Conn, urex.Listener) {
						return func(context.Context, urex.Conn, urex.Listener) {}
					})(h)
					h = urex.ConnectMiddleware(func(urex.Handler) func(context.Context, urex.Conn) {
						return func(context.Context, urex.Conn) {}
					})(h)
				}
				rt, _ := streamFixture(t, urex.ByteStreamOptions{
					OnOpen: func(e urex.Endpoint, a urex.Admission) {
						opens++
						endpoint, admission = e, a
						if observer && handlers != 1 || !observer && handlers != 0 {
							t.Errorf("observer order: %d", handlers)
						}
						if err := driver.Wake(); err != nil {
							t.Error(err)
						}
					},
					OnData: func(e urex.Endpoint, c urex.StreamChunk) {
						if opens != 1 || e != endpoint {
							t.Error("input before activation or for a different admission")
						}
						bytes += len(c.Bytes())
					},
				}, driver.Middleware()(h))
				var peer net.Conn
				var conn urex.Conn
				if direction == "outbound" {
					listener := lifetimePeer(t)
					conn, err = rt.Connect("tcp4", listener.Addr().String())
					if err != nil {
						t.Fatal(err)
					}
					pollLifetimeUntil(t, rt, func() bool { return opens == 1 })
					if admission.Conn != conn {
						t.Fatalf("OnOpen reported fd %d, Connect returned %d", admission.Conn, conn)
					}
					if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second)); err != nil {
						t.Fatal(err)
					}
					peer, err = listener.Accept()
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { peer.Close() })
				} else {
					peer = lifetimeClient(t, rt)
				}
				if _, err := peer.Write([]byte("input")); err != nil {
					t.Fatal(err)
				}
				pollLifetimeUntil(t, rt, func() bool { return bytes == 5 && serviced })
				if admission.Outbound != (direction == "outbound") || admission.Conn < 0 {
					t.Fatalf("admission: %+v", admission)
				}
				if direction == "inbound" && admission.Listener < 0 {
					t.Fatalf("transport identity: %+v", admission)
				}
				if e, ok := rt.Endpoint(admission.Conn); !ok || e != endpoint {
					t.Fatal("activation did not carry the live endpoint")
				}
				if opens != 1 {
					t.Fatalf("activation count: %d", opens)
				}
			})
		}
	}
}

func TestByteStreamDoesNotOpenRevokedConnection(t *testing.T) {
	for _, direction := range []string{"inbound", "outbound"} {
		for _, action := range []string{"close", "stop", "expire"} {
			t.Run(direction+"/"+action, func(t *testing.T) {
				var rt *urex.Runtime
				var policy *urex.Policy[int]
				var endpoint urex.Endpoint
				opens, handled, expired := 0, 0, 0
				revoke := func(c urex.Conn) {
					handled++
					var err error
					switch action {
					case "close":
						err = rt.Close(c)
					case "stop":
						err = rt.Shutdown()
					case "expire":
						endpoint, _ = rt.Endpoint(c)
						err = policy.Deadline(endpoint, time.Now().Add(-time.Second))
					}
					if err != nil && !errors.Is(err, urex.ErrWouldBlock) {
						t.Error(err)
					}
				}
				mux := new(urex.ServeMux)
				mux.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { revoke(c) })
				mux.OnConnect(func(_ context.Context, c urex.Conn) { revoke(c) })
				mux.OnError(func(_ context.Context, err error) {
					if err != urex.ErrDeadline {
						t.Errorf("unexpected error %v", err)
						return
					}
					expired++
					if _, live := policy.Local(endpoint); live {
						t.Error("expired endpoint was live inside HandleError")
					}
				})
				h := &streamOpenFinalizer{Handler: mux}
				rt, _, policy = streamPolicyFixture(t, urex.ByteStreamOptions{OnOpen: func(urex.Endpoint, urex.Admission) { opens++ }}, h)
				if direction == "inbound" {
					lifetimeClient(t, rt)
				} else {
					listener := lifetimePeer(t)
					if _, err := rt.Connect("tcp4", listener.Addr().String()); err != nil {
						t.Fatal(err)
					}
				}
				pollLifetimeUntil(t, rt, func() bool { return h.finalized == 1 })
				if action == "expire" && (expired != 1 || policy.Stats().Expired != 1) {
					t.Errorf("expiry callbacks=%d recorded=%d", expired, policy.Stats().Expired)
				}
				if opens != 0 || handled != 1 {
					t.Fatalf("revoked connection: opens=%d handled=%d", opens, handled)
				}
			})
		}
	}
}

func TestByteStreamFailedConnectDoesNotOpenReplacement(t *testing.T) {
	listener := lifetimePeer(t)
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	var opened urex.Endpoint
	opens, closed, failures := 0, 0, 0
	mux := new(urex.ServeMux)
	mux.OnClose(func(context.Context, int32) { closed++ })
	mux.OnError(func(context.Context, error) { failures++ })
	h := &streamOpenFinalizer{Handler: mux}
	rt, _ := streamFixture(t, urex.ByteStreamOptions{OnOpen: func(e urex.Endpoint, _ urex.Admission) {
		opened = e
		opens++
	}}, h)
	conn, err := rt.Connect("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	old, ok := rt.Endpoint(conn)
	if !ok {
		t.Fatal("missing pending admission")
	}
	pollLifetimeUntil(t, rt, func() bool { return closed == 1 })
	if opens != 0 || failures != 1 || h.finalized != 1 {
		t.Fatalf("failed connection: opens=%d failures=%d finalizers=%d", opens, failures, h.finalized)
	}
	replacement := lifetimePeer(t)
	if _, err := rt.Connect("tcp4", replacement.Addr().String()); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return opens == 1 })
	if opened == old {
		t.Fatal("reused admission retained the failed connection's identity")
	}
}

func TestByteStreamOpenWithInitiallyEndedInput(t *testing.T) {
	var rt *urex.Runtime
	var stream *urex.ByteStream
	var admission urex.Admission
	opens, ends := 0, 0
	mux := new(urex.ServeMux)
	mux.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) {
		e, ok := rt.Endpoint(conn)
		if !ok {
			t.Fatal("missing admission")
		}
		if err := stream.End(e, urex.Input); err != nil {
			t.Fatal(err)
		}
	})
	h := &streamOpenFinalizer{Handler: mux}
	rt, stream = streamFixture(t, urex.ByteStreamOptions{
		OnOpen: func(_ urex.Endpoint, a urex.Admission) {
			opens++
			admission = a
			if ends != 1 {
				t.Error("handler's input end was reordered after activation")
			}
		},
		OnEnd: func(_ urex.Endpoint, d urex.Direction) {
			if d == urex.Input {
				ends++
			}
		},
		OnData: func(urex.Endpoint, urex.StreamChunk) { t.Error("input after End(Input)") },
	}, h)
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return opens == 1 })
	for range 30 {
		if err := rt.Poll(); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
			t.Fatal(err)
		}
	}
	if opens != 1 || ends != 1 {
		t.Fatalf("blocked first receive: opens=%d ends=%d", opens, ends)
	}
	if err := rt.Close(admission.Conn); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return h.finalized == 1 })
}
