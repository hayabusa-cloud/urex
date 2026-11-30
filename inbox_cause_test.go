// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/zcall"
)

func TestFramedConnectRefusal(t *testing.T) {
	for _, schedule := range []string{"return", "close-in-handler"} {
		t.Run(schedule, func(t *testing.T) { checkFramedConnectRefusal(t, schedule == "close-in-handler") })
	}
}

func refusedTCPAddress(t *testing.T) string {
	t.Helper()
	// Keep the address bound without listening so another socket cannot take it.
	refusing, err := sock.NewNetTCPSocket(false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = refusing.Close() })
	if err := refusing.Bind(sock.NewSockaddrInet4([4]byte{127, 0, 0, 1}, 0)); err != nil {
		t.Fatal(err)
	}
	address, err := sock.GetSockname(refusing.FD())
	if err != nil {
		t.Fatal(err)
	}
	return sock.SockaddrToTCPAddr(address).String()
}

func checkFramedConnectRefusal(t *testing.T, closeInHandler bool) {
	address := refusedTCPAddress(t)
	listener := lifetimePeer(t).(*net.TCPListener)
	var rt *urex.Runtime
	var frames *urex.Framed
	var policy *urex.Policy[int]
	var conn urex.Conn
	var original, replacement urex.Endpoint
	var inbox urex.Inbox
	var sealed urex.Record
	reports, disconnects, receipts, finalized := 0, 0, 0, 0
	refused := zcall.Errno(zcall.ECONNREFUSED)
	take := func() {
		t.Helper()
		if _, got := inbox.Take(); !errors.Is(got, refused) {
			t.Errorf("original inbox = %v, want %v", got, refused)
		}
	}
	mux := new(urex.ServeMux)
	mux.OnError(func(_ context.Context, cause error) {
		reports++
		if !errors.Is(cause, refused) {
			t.Errorf("connect error = %v, want %v", cause, refused)
		}
		take()
		if _, ok := policy.Local(original); ok {
			t.Error("failed endpoint still grants local access")
		}
		if receipt, got := frames.TrySend(original, sealed); got != urex.ErrClosed || receipt != (urex.Receipt{}) {
			t.Errorf("failed endpoint offered record: receipt %v, err %v", receipt, got)
		}
		if closeInHandler {
			if err := rt.Close(conn); err != nil {
				t.Fatal(err)
			}
		}
	})
	mux.OnDisconnect(func(context.Context, urex.Conn) {
		if replacement == (urex.Endpoint{}) {
			disconnects++
			take()
		}
	})
	mux.OnClose(func(_ context.Context, fd int32) {
		if replacement != (urex.Endpoint{}) {
			return
		}
		next, err := rt.Connect("tcp4", listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		var ok bool
		replacement, ok = rt.Endpoint(next)
		if !ok || replacement == original || next != urex.Conn(fd) || next != conn {
			t.Fatal("fixture did not reuse the descriptor for a fresh admission")
		}
	})
	connected := false
	mux.OnConnect(func(context.Context, urex.Conn) { connected = true })
	rt, frames, policy = nativePolicyFixture(t, urex.FramedOptions{
		Residents: 2, Messages: 1, MaxMessage: 16, OnReceipt: func(urex.Receipt) { receipts++ },
	}, mux, func(o *urex.PolicyOptions[int]) { o.Finalize = func(*int) { finalized++ } })

	conn, err := rt.Connect("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	original, _ = rt.Endpoint(conn)
	inbox, err = frames.Inbox(original)
	if err != nil {
		t.Fatal(err)
	}
	sealed = nativeRecord(t, frames, original, []byte("old"))
	if _, err := frames.TrySend(original, sealed); err != urex.ErrNotConnected {
		t.Fatalf("pending offer = %v", err)
	}
	pollLifetimeUntil(t, rt, func() bool { return connected })
	take()
	if reports != 1 || disconnects != 1 || receipts != 0 || finalized != 0 || policy.Stats().Residents != 2 {
		t.Fatalf("reports %d, disconnects %d, receipts %d, finalizers %d, residents %d", reports, disconnects, receipts, finalized, policy.Stats().Residents)
	}
	if err := sealed.Return(); err != nil || finalized != 1 || policy.Stats().Residents != 1 {
		t.Fatalf("return = %v, finalizers %d, residents %d", err, finalized, policy.Stats().Residents)
	}
	if err := sealed.Return(); err != urex.ErrClosed {
		t.Fatalf("second return = %v", err)
	}

	receipt, err := frames.TrySend(replacement, nativeRecord(t, frames, replacement, []byte("z")))
	if err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { res, ok := receipt.Observe(); return ok && res.Done && res.Released })
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
	if err := listener.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var wire [2]byte
	if _, err := io.ReadFull(peer, wire[:]); err != nil || wire != [2]byte{1, 'z'} {
		t.Fatalf("replacement frame = %x, err %v", wire, err)
	}
}

func TestConnectRefusalReturnsOutboundPermit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		residents int
		wantError error
	}{
		{"last slot held until callback returns", 2, urex.ErrWouldBlock},
		{"spare slot admits fallback in callback", 3, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refused := refusedTCPAddress(t)
			healthy := lifetimePeer(t).Addr().String()
			var rt *urex.Runtime
			var policy *urex.Policy[int]
			var original urex.Endpoint
			var reject, reported, connected bool
			mux := new(urex.ServeMux)
			mux.OnConnect(func(context.Context, urex.Conn) { connected = true })
			mux.OnError(func(_ context.Context, cause error) {
				if reported || !errors.Is(cause, zcall.Errno(zcall.ECONNREFUSED)) {
					t.Fatalf("unexpected error callback: %v", cause)
				}
				reported = true
				if s := policy.Stats(); s.Outbound != 0 || s.Residents != 1 {
					t.Fatalf("on refusal: outbound %d, residents %d", s.Outbound, s.Residents)
				}
				if _, live := policy.Local(original); live {
					t.Fatal("failed connection still grants local access")
				}
				if ticket, err := policy.Reserve(original, urex.Resources{Waiters: 1}); err != urex.ErrClosed {
					if err == nil {
						_ = ticket.Return()
					}
					t.Errorf("reserve on failed connection = %v", err)
				}
				reject = true
				if _, err := rt.Connect("tcp4", healthy); err != urex.ErrAdmission {
					t.Fatalf("initializer refusal = %v", err)
				}
				reject = false
				if s := policy.Stats(); s.Outbound != 0 || s.Residents != 2 {
					t.Fatalf("after rollback: outbound %d, residents %d", s.Outbound, s.Residents)
				}
				if _, err := rt.Connect("tcp4", healthy); err != tc.wantError {
					t.Fatalf("in-callback fallback = %v, want %v", err, tc.wantError)
				}
			})
			rt, policy = startFramedTestRuntime(t, mux, nil, urex.PolicyOptions[int]{
				Residents: tc.residents, Outbound: 1,
				Reservations: 1, Budget: urex.Resources{Waiters: 1},
				Initialize: func(*int, urex.Admission) error {
					if reject {
						return urex.ErrAdmission
					}
					return nil
				},
			})
			conn, err := rt.Connect("tcp4", refused)
			if err != nil {
				t.Fatal(err)
			}
			var ok bool
			if original, ok = rt.Endpoint(conn); !ok {
				t.Fatal("missing pending endpoint")
			}
			pollLifetimeUntil(t, rt, func() bool { return reported })
			if tc.wantError != nil {
				if _, err := rt.Connect("tcp4", healthy); err != nil {
					t.Fatalf("fallback after callback exit = %v", err)
				}
			}
			pollLifetimeUntil(t, rt, func() bool { return connected })
		})
	}
}

func TestResetReturnsOutboundPermit(t *testing.T) {
	for _, path := range []string{"receive", "send"} {
		t.Run(path, func(t *testing.T) {
			peer := lifetimePeer(t).(*net.TCPListener)
			address := peer.Addr().String()
			var rt *urex.Runtime
			var policy *urex.Policy[int]
			var original urex.Endpoint
			var connects, reports int
			var retryErr error
			h := new(urex.ServeMux)
			h.OnConnect(func(_ context.Context, conn urex.Conn) {
				connects++
				if connects == 1 && path == "send" {
					// Queue the write before the runtime arms its first read.
					if err := rt.Send(conn, []byte("x")); err != nil {
						t.Errorf("first send: %v", err)
					}
				}
			})
			h.OnError(func(_ context.Context, cause error) {
				reports++
				if reports != 1 || !errors.Is(cause, zcall.Errno(zcall.ECONNRESET)) && !errors.Is(cause, zcall.Errno(zcall.EPIPE)) {
					t.Errorf("unexpected error callback %d: %v", reports, cause)
					return
				}
				if s := policy.Stats(); s.Outbound != 0 || s.Residents != 1 {
					t.Errorf("during reset: outbound %d, residents %d", s.Outbound, s.Residents)
				}
				if _, ok := policy.Local(original); ok {
					t.Error("reset connection still grants local access")
				}
				ticket, err := policy.Reserve(original, urex.Resources{Waiters: 1})
				if err != urex.ErrClosed {
					t.Errorf("reserve on reset connection = %v", err)
					if err == nil {
						_ = ticket.Return()
					}
				}
				_, retryErr = rt.Connect("tcp4", address)
			})
			rt, policy = startFramedTestRuntime(t, h, nil, urex.PolicyOptions[int]{
				Residents: 2, Outbound: 1, Reservations: 1, Budget: urex.Resources{Waiters: 1},
			})
			conn, err := rt.Connect("tcp4", address)
			if err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return connects == 1 })
			var ok bool
			if original, ok = rt.Endpoint(conn); !ok {
				t.Fatal("missing established endpoint")
			}
			if err := peer.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			remote, err := peer.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			if err := remote.SetLinger(0); err != nil {
				remote.Close()
				t.Fatal(err)
			}
			if err := remote.Close(); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return reports > 0 })
			if retryErr != nil {
				t.Fatalf("replacement during error callback: %v", retryErr)
			}
			pollLifetimeUntil(t, rt, func() bool { return connects == 2 })
		})
	}
}

func TestInboxCauseDuringRejectedSend(t *testing.T) {
	for _, state := range []string{"empty", "queued", "queued-eof", "drained-eof", "ended"} {
		for _, cause := range []error{urex.ErrPolicyGuard, urex.ErrDeadline} {
			name := "guard"
			if cause == urex.ErrDeadline {
				name = "deadline"
			}
			t.Run(state+"/"+name, func(t *testing.T) { checkInboxCause(t, state, cause) })
		}
	}
}

func checkInboxCause(t *testing.T, state string, cause error) {
	var rt *urex.Runtime
	var policy *urex.Policy[int]
	var endpoint urex.Endpoint
	var inbox urex.Inbox
	var accepted, inputEnded, reject bool
	var order []string
	want := cause
	switch state {
	case "drained-eof":
		want = io.EOF
	case "ended":
		want = urex.ErrClosed
	}
	observe := func(where string) {
		t.Helper()
		if _, live := policy.Local(endpoint); live {
			t.Errorf("%s: live after rejection", where)
		}
		message, got := inbox.Take()
		if got == nil {
			_ = message.Return()
		}
		order = append(order, where)
		if got != want {
			t.Errorf("%s: Take = %v, want %v", where, got, want)
		}
	}
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { endpoint, accepted = rt.Endpoint(c) })
	h.OnError(func(_ context.Context, err error) {
		if !reject || err != cause {
			t.Errorf("unexpected HandleError: %v", err)
			return
		}
		observe("HandleError")
	})
	var pending urex.Receipt
	finalized := 0
	frames, err := urex.NewFramed(urex.FramedOptions{Residents: 1, Blocks: 2, Records: 2, Messages: 4, MaxMessage: 1,
		OnEnd: func(_ urex.Endpoint, dir urex.Direction) {
			if dir == urex.Input {
				inputEnded = true
			}
		},
		OnReceipt: func(receipt urex.Receipt) {
			if receipt != pending {
				t.Error("different receipt at shutdown")
			}
			observe("OnReceipt")
			if err := receipt.Return(); err != nil {
				t.Errorf("return published receipt: %v", err)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, policy = startFramedTestRuntime(t, h, frames, urex.PolicyOptions[int]{
		Residents: 1, Inbound: 1, Reservations: 8, ControlReservations: 1,
		Budget:         urex.Resources{Bytes: 1 << 17, Blocks: 16, Records: 8, Spans: 16, Requests: 4, Receipts: 2, Waiters: 4},
		ControlReserve: urex.Resources{Requests: 2},
		Rules: []urex.PolicyRule[int]{{At: urex.SendFrontier, Check: func(v urex.PolicyView[int]) bool {
			return *v.Local == 0
		}}},
		Finalize: func(*int) { finalized++ },
	})
	peer := lifetimeClient(t, rt).(*net.TCPConn)
	pollLifetimeUntil(t, rt, func() bool { return accepted })
	inbox, err = frames.Inbox(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	rejected := nativeRecord(t, frames, endpoint, []byte{'r'})
	defer func() { _ = rejected.Return() }()
	if _, err := peer.Write([]byte{1, 'h'}); err != nil {
		t.Fatal(err)
	}
	var held urex.Message
	pollLifetimeUntil(t, rt, func() bool {
		held, err = inbox.Take()
		if err != nil && err != urex.ErrWouldBlock {
			t.Fatal(err)
		}
		return err == nil
	})
	defer func() { _ = held.Return() }()
	switch state {
	case "queued", "queued-eof":
		if _, err := peer.Write([]byte{1, 'q'}); err != nil {
			t.Fatal(err)
		}
		// Four records include one sealed output, one taken input and at most one assembling input.
		pollLifetimeUntil(t, rt, func() bool { return policy.Stats().Used.Records == 4 })
		if state == "queued-eof" {
			if err := peer.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			// EOF returns the unused assembly reservation, leaving one queued input.
			pollLifetimeUntil(t, rt, func() bool { return policy.Stats().Used.Records == 3 })
			if inputEnded {
				t.Fatal("input-end notification preceded delivery of queued input")
			}
		}
	case "drained-eof":
		if err := peer.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		pollLifetimeUntil(t, rt, func() bool { return inputEnded })
		if _, err := inbox.Take(); err != io.EOF {
			t.Fatalf("before rejection: %v", err)
		}
	case "ended":
		if err := frames.End(endpoint, urex.Input); err != nil {
			t.Fatal(err)
		}
		if _, err := inbox.Take(); err != urex.ErrClosed {
			t.Fatalf("before rejection: %v", err)
		}
	case "empty":
		if _, err := inbox.Take(); err != urex.ErrWouldBlock {
			t.Fatalf("before rejection: %v", err)
		}
	}
	pending, err = frames.TrySend(endpoint, nativeRecord(t, frames, endpoint, []byte{'p'}))
	if err != nil {
		t.Fatal(err)
	}
	if cause == urex.ErrDeadline {
		if err := policy.Deadline(endpoint, time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
	} else {
		local, live := policy.Local(endpoint)
		if !live {
			t.Fatal("endpoint retired before installing the send guard input")
		}
		*local = 1
	}
	reject = true
	result, err := frames.TrySend(endpoint, rejected)
	if result != (urex.Receipt{}) || err != cause {
		t.Fatalf("TrySend: %v, %v", result, err)
	}
	observe("caller")
	if !slices.Equal(order, []string{"HandleError", "OnReceipt", "caller"}) {
		t.Fatalf("callback order = %v", order)
	}
	if string(held.Bytes(0)) != "h" || finalized != 0 {
		t.Fatal("consumer lost its input across stop")
	}
	if err := rejected.Return(); err != nil {
		t.Errorf("refused output lost ownership: %v", err)
	}
	if err := held.Return(); err != nil {
		t.Errorf("return input: %v", err)
	}
	pollLifetimeUntil(t, rt, func() bool { return policy.Stats().Residents == 0 })
	if finalized != 1 || policy.Stats().Used != (urex.Resources{}) {
		t.Fatal("incomplete retirement after returns")
	}
}
