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
