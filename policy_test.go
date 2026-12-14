// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func policyRuntime(t *testing.T, p urex.RuntimePolicy, h urex.Handler, start bool) *urex.Runtime {
	t.Helper()
	opts := urex.DefaultRuntimeOptions()
	opts.Policy = p
	opts.MaxPendingSends, opts.MaxPendingSendBytes = 4, 1024
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18 }}
	rt, err := urex.NewRuntime(h, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if start {
		if err := rt.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	return rt
}

func TestPolicyInboundOutboundLocalAndRetainedCapacity(t *testing.T) {
	finalized := 0
	p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1, Outbound: 1,
		Reservations: 1, Budget: urex.Resources{Bytes: 16},
		Initialize: func(s *int, a urex.Admission) error {
			*s = 17
			if a.Outbound {
				*s = 23
			}
			return nil
		},
		Finalize: func(*int) { finalized++ }})
	if err != nil {
		t.Fatal(err)
	}
	h := new(urex.ServeMux)
	var rt *urex.Runtime
	var endpoint urex.Endpoint
	var conn urex.Conn
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
		conn = c
		endpoint, _ = rt.Endpoint(c)
		if state, ok := p.Local(endpoint); !ok || *state != 17 {
			t.Fatal("missing inbound state")
		}
	})
	rt = policyRuntime(t, p, h, true)
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Inbound == 1 })
	ticket, err := p.Reserve(endpoint, urex.Resources{Bytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Inbound == 0 })
	peer := lifetimePeer(t)
	if _, err := rt.Connect("tcp4", peer.Addr().String()); !errors.Is(err, urex.ErrWouldBlock) {
		t.Fatalf("retained resident admitted: %v", err)
	}
	if finalized != 0 {
		t.Fatal("finalized retained state")
	}
	// Settle the target CQE before returning the independent reservation.
	for range 50 {
		_ = rt.Poll()
	}
	if err := ticket.Return(); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return finalized == 1 })
	out, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fresh, ok := rt.Endpoint(out)
	if !ok || fresh == endpoint {
		t.Fatal("outbound identity was not fresh")
	}
	if state, ok := p.Local(fresh); !ok || *state != 23 {
		t.Fatal("missing outbound state")
	}
	if _, ok := p.Local(endpoint); ok {
		t.Fatal("stale local lookup reached outbound admission")
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if finalized != 2 || p.Stats().Residents != 0 {
		t.Fatal("mandatory cleanup depended on handlers")
	}
}

func TestPolicyDeadlineWithoutTrafficOrTick(t *testing.T) {
	for _, run := range []bool{false, true} {
		t.Run(map[bool]string{false: "poll", true: "run"}[run], func(t *testing.T) {
			p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 2, Outbound: 2, Lifetime: time.Hour, MaxExpired: 1})
			if err != nil {
				t.Fatal(err)
			}
			h := new(urex.ServeMux)
			var rt *urex.Runtime
			connected, expired := 0, 0
			h.OnConnect(func(_ context.Context, conn urex.Conn) {
				e, ok := rt.Endpoint(conn)
				if !ok || p.NextDeadline().IsZero() {
					t.Fatal("connected endpoint has no policy deadline")
				}
				// Start the short deadline once the connection can sit idle.
				if err := p.Deadline(e, time.Now().Add(10*time.Millisecond)); err != nil {
					t.Fatal(err)
				}
				connected++
			})
			h.OnError(func(_ context.Context, err error) {
				if errors.Is(err, urex.ErrDeadline) {
					expired++
				} else {
					t.Errorf("runtime error: %v", err)
				}
			})
			h.OnClose(func(context.Context, int32) {
				if run && p.Stats().Outbound == 0 {
					rt.Stop()
				}
			})
			rt = policyRuntime(t, p, h, !run)
			peer := lifetimePeer(t)
			for range 2 {
				if _, err := rt.Connect("tcp4", peer.Addr().String()); err != nil {
					t.Fatal(err)
				}
			}
			if run {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if err := rt.Run(ctx); err != nil {
					t.Fatal(err)
				}
			} else {
				pollLifetimeUntil(t, rt, func() bool { return p.Stats().Residents == 0 })
			}
			if connected != 2 || expired != 2 || p.Stats().Expired != 2 {
				t.Fatalf("connected=%d deadline errors=%d stats=%+v", connected, expired, p.Stats())
			}
		})
	}
}

func TestPolicyRawIdleUsesReapedProgressBeforeExpiry(t *testing.T) {
	p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1, IdleTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	h := new(urex.ServeMux)
	data := 0
	h.OnData(func(context.Context, urex.Conn, []byte) { data++ })
	rt := policyRuntime(t, p, h, true)
	client := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Inbound == 1 })
	if _, err := client.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	// Leave the receive queued until the deadline that admission armed has elapsed.
	waitForQueuedCQEs(t, rt.Ring(), 1)
	due := p.NextDeadline()
	if due.IsZero() {
		t.Fatal("missing idle deadline")
	}
	time.Sleep(time.Until(due))
	if err := rt.Poll(); err != nil {
		t.Fatal(err)
	}
	if data != 1 || p.Stats().Expired != 0 || !p.NextDeadline().After(due) {
		t.Fatalf("receive failed to refresh idle: data=%d due=%v next=%v stats=%+v", data, due, p.NextDeadline(), p.Stats())
	}
}

func TestPolicyExpiryBeforeQueuedRawSend(t *testing.T) {
	p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1})
	if err != nil {
		t.Fatal(err)
	}
	h := new(urex.ServeMux)
	var rt *urex.Runtime
	var conn urex.Conn
	var endpoint urex.Endpoint
	var written, expired int
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
		conn = c
		endpoint, _ = rt.Endpoint(c)
		for _, b := range []byte{'a', 'b'} {
			if err := rt.Send(c, []byte{b}); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
				t.Errorf("queue send: %v", err)
			}
		}
	})
	h.OnWritten(func(_ context.Context, c urex.Conn, n int) {
		written++
		if c != conn || n != 1 || written != 1 {
			t.Errorf("write notification %d on %d for %d bytes", written, c, n)
		}
		if err := p.Deadline(endpoint, time.Now().Add(-time.Second)); err != nil {
			t.Errorf("arm deadline: %v", err)
		}
	})
	h.OnError(func(_ context.Context, err error) {
		if !errors.Is(err, urex.ErrDeadline) {
			t.Errorf("unexpected error: %v", err)
			return
		}
		expired++
		if _, live := rt.Endpoint(conn); live || p.Stats().Expired != 1 {
			t.Errorf("deadline callback saw live endpoint %t and %d expiries", live, p.Stats().Expired)
		}
	})
	rt = policyRuntime(t, p, h, true)
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return expired > 0 && p.Stats().Residents == 0 })
	if written != 1 || expired != 1 || p.Stats().Expired != 1 {
		t.Fatalf("written %d, deadline notifications %d, recorded expiries %d", written, expired, p.Stats().Expired)
	}
}

func TestHandlerSendReportsEachFailureOnce(t *testing.T) {
	for _, name := range []string{"direct", "echo", "forward", "effect", "middleware"} {
		t.Run(name, func(t *testing.T) {
			p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1,
				Rules: []urex.PolicyRule[int]{{At: urex.SendFrontier, Check: func(urex.PolicyView[int]) bool { return false }}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var rt *urex.Runtime
			var conn urex.Conn
			var events []error
			mux := new(urex.ServeMux)
			mux.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c })
			mux.OnDisconnect(func(context.Context, urex.Conn) { events = append(events, nil) })
			mux.OnError(func(ctx context.Context, cause error) {
				events = append(events, cause)
				if len(events) == 1 && cause == urex.ErrPolicyGuard {
					// This is a second send on the stopped admission, before disconnect.
					urex.NewEchoHandler(rt).HandleData(ctx, conn, []byte("second"))
				}
			})
			protocol := func(c urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
				return urex.RecvBind(c, nil, func(data []byte) kont.Eff[struct{}] {
					return kont.Bind[kont.Resumed, int, struct{}](urex.PerformSend(c, data), func(int) kont.Eff[struct{}] {
						t.Fatal("rejected send resumed")
						return kont.Pure(struct{}{})
					})
				})
			}
			var h urex.Handler = mux
			switch name {
			case "direct":
				mux.OnData(func(_ context.Context, c urex.Conn, data []byte) {
					if err := rt.Send(c, data); err != urex.ErrPolicyGuard {
						t.Fatal("Send", err)
					}
				})
			case "echo":
				h = urex.CombineHandlers(mux, urex.NewEchoHandler(nil))
			case "forward":
				h = urex.CombineHandlers(mux, urex.NewForwardHandler(nil, func(c urex.Conn) urex.Conn { return c }))
			case "effect":
				h = urex.CombineHandlers(mux, urex.NewEffHandler(nil, protocol))
			case "middleware":
				h = urex.CombineHandlers(mux, urex.EffMiddleware(nil, protocol)(urex.NoopHandler{}))
			}
			rt = policyRuntime(t, p, h, true)
			peer := lifetimeClient(t, rt)
			if _, err := peer.Write([]byte("first")); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return p.Stats().Retired == 1 })
			if !slices.Equal(events, []error{urex.ErrPolicyGuard, urex.ErrClosed, nil}) {
				t.Fatalf("observed %v, want guard, closed, disconnect", events)
			}
		})
	}
}

func TestPolicyGuardFailureReentryPreservesBorrow(t *testing.T) {
	var rt *urex.Runtime
	var endpoint urex.Endpoint
	var conn urex.Conn
	finalized, failures, dataCalls := 0, 0, 0
	p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1,
		Initialize: func(s *int, _ urex.Admission) error { *s = 42; return nil },
		Finalize:   func(*int) { finalized++ },
		Rules:      []urex.PolicyRule[int]{{At: urex.SendFrontier, Check: func(urex.PolicyView[int]) bool { return false }}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c; endpoint, _ = rt.Endpoint(c) })
	h.OnError(func(_ context.Context, err error) {
		if !errors.Is(err, urex.ErrPolicyGuard) {
			t.Errorf("unexpected error: %v", err)
			return
		}
		failures++
		if err := rt.Send(conn, []byte{1}); !errors.Is(err, urex.ErrClosed) {
			t.Error("guard reentry remained eligible")
		}
	})
	h.OnData(func(_ context.Context, c urex.Conn, _ []byte) {
		dataCalls++
		borrow, ok := p.Local(endpoint)
		if !ok {
			t.Fatal("missing callback state")
		}
		if err := rt.Send(c, []byte{1}); !errors.Is(err, urex.ErrPolicyGuard) {
			t.Fatal(err)
		}
		if finalized != 0 || *borrow != 42 {
			t.Fatal("close during callback invalidated local borrow")
		}
		if _, ok := p.Local(endpoint); ok {
			t.Fatal("stop did not revoke lookup")
		}
	})
	rt = policyRuntime(t, p, h, true)
	client := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Inbound == 1 })
	if _, err := client.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return finalized == 1 })
	if failures != 1 || dataCalls != 1 {
		t.Fatal("guard was recursive or dropped the data frontier")
	}
}

func TestPolicyConstructorAndBinding(t *testing.T) {
	for _, opts := range []urex.PolicyOptions[int]{
		{}, {Residents: 1, Inbound: 2}, {Residents: 1, ControlReservations: 1},
		{Residents: 1, Budget: urex.Resources{Bytes: -1}}, {Residents: 1, ControlReserve: urex.Resources{Bytes: 1}},
		{Residents: 1, Rules: []urex.PolicyRule[int]{{At: urex.SendFrontier}}},
	} {
		if _, err := urex.NewPolicy(opts); !errors.Is(err, urex.ErrInvalidParam) {
			t.Fatal("invalid capacity or missing guard producer accepted")
		}
	}
	var nilPolicy *urex.Policy[int]
	if _, err := urex.NewRuntime(nil, urex.RuntimeOptions{Policy: nilPolicy}); !errors.Is(err, urex.ErrInvalidParam) {
		t.Fatal("typed nil binding accepted")
	}
	p, _ := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1})
	first := policyRuntime(t, p, nil, true)
	if _, err := urex.NewRuntime(nil, urex.RuntimeOptions{Policy: p}); !errors.Is(err, urex.ErrHandlerBound) {
		t.Fatal("shared binding accepted")
	}
	if err := first.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := urex.NewRuntime(nil, urex.RuntimeOptions{Policy: p}); !errors.Is(err, urex.ErrHandlerBound) {
		t.Fatal("retired binding reused")
	}
}

func TestPolicyShutdownRetainsOutstandingReservation(t *testing.T) {
	p, _ := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Outbound: 1, Reservations: 1, Budget: urex.Resources{Bytes: 1}})
	rt := policyRuntime(t, p, nil, true)
	peer := lifetimePeer(t)
	conn, err := rt.Connect("tcp4", peer.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	e, _ := rt.Endpoint(conn)
	ticket, err := p.Reserve(e, urex.Resources{Bytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer ticket.Return()
	if err := rt.Shutdown(); !errors.Is(err, urex.ErrDrainTimeout) {
		t.Fatalf("shutdown dropped retained residency: %v", err)
	}
	if p.Stats().Outbound != 0 || p.Stats().Residents != 1 {
		t.Fatal("logical stop conflated with resident retirement")
	}
	if err := ticket.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyInboundCapacityAndOutboundFilter(t *testing.T) {
	opened := 0
	p, _ := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1, Outbound: 1,
		Filter: func(a urex.Admission) bool { return !a.Outbound }})
	h := new(urex.ServeMux)
	h.OnAccept(func(context.Context, urex.Conn, urex.Listener) { opened++ })
	rt := policyRuntime(t, p, h, true)
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return opened == 1 })
	lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Rejected == 1 })
	if opened != 1 || p.Stats().Residents != 1 {
		t.Fatal("full inbound capacity published an endpoint")
	}
	if _, err := rt.Connect("tcp4", "127.0.0.1:1"); !errors.Is(err, urex.ErrAdmission) {
		t.Fatal("outbound filter did not reject before acquisition")
	}
}

// A connection-context guard has an accept-time entry. A policy delivery rule
// can separately protect inbound and outbound connections at the same frontier.
func TestDeliveryGuardDirections(t *testing.T) {
	for _, kind := range []string{"middleware", "dispatcher", "policy"} {
		t.Run(kind, func(t *testing.T) {
			opts := urex.PolicyOptions[int]{Residents: 2, Inbound: 1, Outbound: 1}
			var checks []bool
			if kind == "policy" {
				opts.Rules = []urex.PolicyRule[int]{{At: urex.DeliveryFrontier, Check: func(v urex.PolicyView[int]) bool { checks = append(checks, v.Admission.Outbound); return false }}}
			}
			p, err := urex.NewPolicy(opts)
			if err != nil {
				t.Fatal(err)
			}
			h := new(urex.ServeMux)
			var accepted, connected bool
			var delivered []byte
			var policyErrors, contextErrors int
			h.OnAccept(func(context.Context, urex.Conn, urex.Listener) { accepted = true })
			h.OnConnect(func(context.Context, urex.Conn) { connected = true })
			record := func(_ context.Context, _ urex.Conn, data []byte) { delivered = append(delivered, data...) }
			h.OnError(func(_ context.Context, err error) {
				var guard *urex.GuardViolation
				switch {
				case errors.Is(err, urex.ErrPolicyGuard):
					policyErrors++
				case errors.As(err, &guard):
					contextErrors++
				default:
					t.Error(err)
				}
			})
			entries := urex.NewConnContextMap()
			never := cove.ExprFalse[urex.ConnContext]()
			var handler urex.Handler
			if kind == "dispatcher" {
				route := new(urex.ServeMux)
				route.OnData(record)
				tree := new(urex.HandlerTree)
				tree.UseGuard(0, 0, never)
				tree.Register(1, route)
				tree.Build()
				handler = urex.NewGuardedCodeDispatcher(tree, h, func([]byte) urex.EventCode { return 1 }, entries, nil)
			} else {
				h.OnData(record)
				handler = urex.GuardExprMiddleware(nil, entries, urex.RequireConnExpr("refuse", never))(h)
			}
			rt := policyRuntime(t, p, urex.WithConnContext(entries)(handler), true)
			inbound := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return accepted })
			if _, err = inbound.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return policyErrors+contextErrors == 1 })
			listener := lifetimePeer(t)
			if _, err = rt.Connect("tcp4", listener.Addr().String()); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return connected })
			if err = listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			outbound, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer outbound.Close()
			if _, err = outbound.Write([]byte{2}); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return len(delivered)+policyErrors+contextErrors == 2 })
			if kind == "policy" {
				if policyErrors != 2 || len(checks) != 2 || checks[0] || !checks[1] || len(delivered) != 0 || contextErrors != 0 {
					t.Fatalf("policy checks %v, errors %d/%d, delivered %v", checks, policyErrors, contextErrors, delivered)
				}
			} else if contextErrors != 1 || policyErrors != 0 || len(delivered) != 1 || delivered[0] != 2 {
				t.Fatalf("context errors %d/%d, delivered %v", policyErrors, contextErrors, delivered)
			}
		})
	}
}
