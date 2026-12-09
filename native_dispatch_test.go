// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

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

func TestNativeEndOwnsDispatch(t *testing.T) {
	for _, raw := range []bool{false, true} {
		for _, action := range []string{"poll", "shutdown", "stop"} {
			name := "framed/" + action
			if raw {
				name = "stream/" + action
			}
			t.Run(name, func(t *testing.T) {
				var rt *urex.Runtime
				var endpoint urex.Endpoint
				var provider interface {
					Borrow(urex.Endpoint, int) (urex.Draft, error)
					TrySend(urex.Endpoint, urex.Record) (urex.Receipt, error)
					End(urex.Endpoint, urex.Direction) error
				}
				inNotice := false
				notices, stopped := 0, 0
				h := new(urex.ServeMux)
				h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { endpoint, _ = rt.Endpoint(c) })
				h.OnError(func(_ context.Context, err error) { t.Errorf("runtime: %v", err) })
				h.OnStop(func(context.Context) {
					if inNotice {
						t.Error("shutdown overtook OnEnd")
					}
					stopped++
				})
				onEnd := func(e urex.Endpoint, direction urex.Direction) {
					if direction != urex.Input {
						return
					}
					inNotice = true
					notices++
					if err := rt.Poll(); err != urex.ErrWouldBlock {
						t.Errorf("OnEnd Poll: %v", err)
					}
					held, err := provider.Borrow(e, 1)
					if err != nil {
						t.Fatal(err)
					}
					switch action {
					case "shutdown":
						if err := rt.Shutdown(); err != urex.ErrWouldBlock {
							t.Errorf("OnEnd Shutdown: %v", err)
						}
					case "stop":
						rt.Stop()
					}
					var want error
					if action != "poll" {
						want = urex.ErrClosed
					}
					for _, size := range []int{0, 1} {
						d, err := provider.Borrow(e, size)
						issued := d != (urex.Draft{})
						if err != want || issued != (want == nil) {
							t.Errorf("Borrow(%d) after %s: issued=%v, err=%v, want %v", size, action, issued, err, want)
						}
						if issued {
							if err := d.Abort(); err != nil {
								t.Fatal(err)
							}
						}
					}
					held.Bytes(0)[0] = 1
					record, err := held.Commit(1)
					if err != nil {
						t.Fatal(err)
					}
					if action != "poll" {
						if r, err := provider.TrySend(urex.Endpoint{}, record); err != urex.ErrInvalidParam || r != (urex.Receipt{}) {
							t.Errorf("TrySend on wrong endpoint after %s: receipt=%v, err=%v", action, r, err)
						}
						r, err := provider.TrySend(e, record)
						if err != urex.ErrClosed || r != (urex.Receipt{}) {
							t.Errorf("TrySend after %s: issued receipt=%t, err=%v, want ErrClosed", action, r != (urex.Receipt{}), err)
						}
					}
					if err := record.Return(); err != nil {
						t.Fatal(err)
					}
					if err := rt.Poll(); err != urex.ErrWouldBlock {
						t.Errorf("second OnEnd Poll: %v", err)
					}
					inNotice = false
				}
				if raw {
					rt, provider = streamFixture(t, urex.ByteStreamOptions{OnEnd: onEnd}, h)
				} else {
					rt, provider, _ = nativeFixture(t, urex.FramedOptions{Residents: 1, OnEnd: onEnd}, h)
				}
				lifetimeClient(t, rt)
				pollLifetimeUntil(t, rt, func() bool { return endpoint != (urex.Endpoint{}) })
				if err := provider.End(endpoint, urex.Input); err != nil {
					t.Fatal(err)
				}
				wantStopped := 1
				if action == "poll" {
					wantStopped = 0
				}
				if notices != 1 || stopped != wantStopped {
					t.Fatalf("notices=%d stopped=%d", notices, stopped)
				}
			})
		}
	}
}

func TestPolicyFailureOwnsDispatch(t *testing.T) {
	for _, trigger := range []string{"check", "deadline", "progress"} {
		t.Run(trigger, func(t *testing.T) {
			var rt *urex.Runtime
			var endpoint urex.Endpoint
			inError := false
			reported, stopped, finalized := 0, 0, 0
			want := urex.ErrDeadline
			if trigger == "check" {
				want = urex.ErrPolicyGuard
			}
			p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Inbound: 1,
				Rules:    []urex.PolicyRule[int]{{At: urex.ResumeFrontier, Check: func(urex.PolicyView[int]) bool { return false }}},
				Finalize: func(*int) { finalized++ },
			})
			if err != nil {
				t.Fatal(err)
			}
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { endpoint, _ = rt.Endpoint(c) })
			h.OnError(func(_ context.Context, err error) {
				if err != want {
					t.Errorf("runtime: %v", err)
					return
				}
				reported++
				inError = true
				if err := rt.Poll(); err != urex.ErrWouldBlock {
					t.Errorf("HandleError Poll: %v", err)
				}
				if err := rt.Shutdown(); err != urex.ErrWouldBlock {
					t.Errorf("HandleError Shutdown: %v", err)
				}
				if finalized != 0 || stopped != 0 {
					t.Error("shutdown overtook policy failure callback")
				}
				inError = false
			})
			h.OnStop(func(context.Context) {
				if inError {
					t.Error("shutdown reentered policy failure callback")
				}
				stopped++
			})
			rt = policyRuntime(t, p, h, true)
			lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return endpoint != (urex.Endpoint{}) })
			if trigger != "check" {
				if err := p.Deadline(endpoint, time.Now().Add(-time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			switch trigger {
			case "check":
				err = p.Check(endpoint, urex.ResumeFrontier)
			case "deadline":
				err = p.Deadline(endpoint, time.Now().Add(time.Hour))
			case "progress":
				err = p.Progress(endpoint)
			}
			if err != want || reported != 1 || finalized != 1 || stopped != 1 || p.Stats().Residents != 0 {
				t.Fatalf("policy failure: err=%v reported=%d finalized=%d stopped=%d residents=%d", err, reported, finalized, stopped, p.Stats().Residents)
			}
		})
	}
}

func TestNativeNotificationsPreserveOuterDispatch(t *testing.T) {
	for _, trigger := range []string{"end", "policy"} {
		t.Run(trigger, func(t *testing.T) {
			var rt *urex.Runtime
			var framed *urex.Framed
			var policy *urex.Policy[int]
			inAccept := false
			stopped, notices := 0, 0
			stop := func() {
				notices++
				if err := rt.Shutdown(); err != urex.ErrWouldBlock {
					t.Errorf("nested Shutdown: %v", err)
				}
			}
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) {
				inAccept = true
				e, _ := rt.Endpoint(conn)
				if trigger == "end" {
					if err := framed.End(e, urex.Input); err != nil {
						t.Error(err)
					}
				} else if err := policy.Check(e, urex.ResumeFrontier); err != urex.ErrPolicyGuard {
					t.Errorf("guard: %v", err)
				}
				if err := rt.Poll(); err != urex.ErrWouldBlock || stopped != 0 {
					t.Errorf("outer dispatch lost: poll=%v stopped=%d", err, stopped)
				}
				inAccept = false
			})
			h.OnError(func(_ context.Context, err error) {
				if trigger != "policy" || err != urex.ErrPolicyGuard {
					t.Errorf("runtime: %v", err)
					return
				}
				stop()
			})
			h.OnStop(func(context.Context) {
				if inAccept {
					t.Error("shutdown overtook accept callback")
				}
				stopped++
			})
			rt, framed, policy = nativePolicyFixture(t, urex.FramedOptions{Residents: 1,
				OnEnd: func(_ urex.Endpoint, _ urex.Direction) { stop() },
			}, h, func(o *urex.PolicyOptions[int]) {
				o.Rules = []urex.PolicyRule[int]{{At: urex.ResumeFrontier, Check: func(urex.PolicyView[int]) bool { return false }}}
				o.Finalize = func(*int) {
					if inAccept {
						t.Error("retirement overtook accept callback")
					}
				}
			})
			lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return stopped == 1 })
			if notices != 1 || policy.Stats().Residents != 0 {
				t.Fatalf("notices=%d residents=%d", notices, policy.Stats().Residents)
			}
		})
	}
}

func TestFramedSendFailureAtReceipt(t *testing.T) {
	for _, tc := range []struct {
		name            string
		abort, endInput bool
	}{{"observe", false, false}, {"abort", true, false}, {"prior-input-end", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			var rt *urex.Runtime
			var f *urex.Framed
			var p *urex.Policy[int]
			var endpoint urex.Endpoint
			var inbox urex.Inbox
			var held urex.Message
			var head, follower urex.Receipt
			var sealed urex.Record
			var cause error
			inputCause := func() error {
				if tc.endInput {
					return urex.ErrClosed
				}
				return cause
			}
			var events []string
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) { endpoint, _ = rt.Endpoint(conn) })
			h.OnError(func(_ context.Context, err error) {
				events = append(events, "error")
				if cause == nil || err != cause {
					t.Errorf("error handler got %v, head got %v", err, cause)
				}
			})
			opts := urex.FramedOptions{Residents: 1, Records: 3, Blocks: 3, Messages: 1, MaxMessage: 64}
			opts.OnReceipt = func(receipt urex.Receipt) {
				result, ok := receipt.Observe()
				if !ok || !result.Done || !result.Released || result.Err == nil || result.Written != 0 {
					t.Errorf("terminal receipt result %+v, present %v", result, ok)
				}
				switch receipt {
				case head:
					cause = result.Err
					if cause == urex.ErrClosed || cause == urex.ErrWouldBlock {
						t.Errorf("failed target lost its socket error: %v", cause)
					}
					events = append(events, "head")
					if _, live := p.Local(endpoint); live {
						t.Error("endpoint still live in failed receipt callback")
					}
					if _, err := inbox.Take(); err != inputCause() {
						t.Errorf("inbox got %v in failed receipt callback, want %v", err, inputCause())
					}
					if got := string(held.Bytes(0)); got != "h" {
						t.Errorf("held input = %q", got)
					}
					before := p.Stats().Used
					if r, err := f.TrySend(endpoint, sealed); r != (urex.Receipt{}) || err != urex.ErrClosed {
						t.Errorf("send from failed receipt accepted=%v, err=%v", r != (urex.Receipt{}), err)
					} else if after := p.Stats().Used; after != before {
						t.Errorf("rejected send changed charges from %+v to %+v", before, after)
					}
					if tc.abort {
						if err := f.Abort(endpoint); err != nil {
							t.Errorf("reentrant abort: %v", err)
						}
					}
				case follower:
					events = append(events, "follower")
					if result.Err != urex.ErrClosed {
						t.Errorf("follower error = %v", result.Err)
					}
				default:
					events = append(events, "unexpected receipt")
				}
				if err := receipt.Return(); err != nil {
					t.Errorf("returning receipt: %v", err)
				}
			}
			rt, f, p = nativeFixture(t, opts, h)
			peer := lifetimeClient(t, rt).(*net.TCPConn)
			if _, err := peer.Write([]byte{1, 'h'}); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return endpoint != (urex.Endpoint{}) })
			var err error
			if inbox, err = f.Inbox(endpoint); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool {
				held, err = inbox.Take()
				if err != nil && err != urex.ErrWouldBlock {
					t.Fatal(err)
				}
				return err == nil
			})
			// The single outstanding message uses the input credit, so a receive
			// cannot consume the peer reset while the owner is servicing the send.
			if tc.endInput {
				if err := f.End(endpoint, urex.Input); err != nil {
					t.Fatal(err)
				}
			}
			sealed = nativeRecord(t, f, endpoint, []byte("s"))
			head, err = f.TrySend(endpoint, nativeRecord(t, f, endpoint, []byte("a")))
			if err != nil {
				t.Fatal(err)
			}
			follower, err = f.TrySend(endpoint, nativeRecord(t, f, endpoint, []byte("b")))
			if err != nil {
				t.Fatal(err)
			}
			// One turn posts the header. The next submits it to the kernel.
			// Payload submission requires another kernel entry on this ring.
			for range 2 {
				if err := rt.Poll(); err != nil && err != urex.ErrWouldBlock {
					t.Fatal(err)
				}
			}
			if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var header [1]byte
			if _, err := io.ReadFull(peer, header[:]); err != nil || header[0] != 1 {
				t.Fatalf("wire header %x, err %v", header, err)
			}
			if err := peer.SetLinger(0); err != nil {
				t.Fatal(err)
			}
			if err := peer.Close(); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool {
				_, pending := follower.Observe()
				return !pending
			})
			if !slices.Equal(events, []string{"head", "error", "follower"}) {
				t.Errorf("notifications %v, initiating cause %v", events, cause)
			}
			if _, err := inbox.Take(); err != inputCause() {
				t.Errorf("inbox after stop = %v, want %v", err, inputCause())
			}
			if err := sealed.Return(); err != nil {
				t.Errorf("returning caller-owned sealed record: %v", err)
			}
			if err := held.Return(); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return p.Stats().Residents == 0 })
			if used := p.Stats().Used; used != (urex.Resources{}) {
				t.Errorf("remaining charges %+v", used)
			}
		})
	}
}
