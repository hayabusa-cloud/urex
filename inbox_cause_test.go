// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex_test

import (
	"context"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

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
