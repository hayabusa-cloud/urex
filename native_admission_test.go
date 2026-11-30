// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

func TestFramedAdmissionFailure(t *testing.T) {
	for _, side := range []string{"accept", "connect"} {
		for _, tc := range []struct {
			failure string
			stop    bool
		}{{"ordinary", false}, {"control", false}, {"expired-prepare", false}, {"expired-open", false},
			{"expired-prepare", true}, {"expired-open", true}} {
			failure := tc.failure
			name := side + "/" + failure
			if tc.stop {
				name += "-shutdown"
			}
			t.Run(name, func(t *testing.T) {
				var rt *urex.Runtime
				var p *urex.Policy[int]
				var f *urex.Framed
				var e urex.Endpoint
				var inbox urex.Inbox
				var opened, reported, stopped int
				var live bool
				var observed error
				want := error(urex.ErrWouldBlock)
				if failure == "expired-prepare" || failure == "expired-open" {
					want = urex.ErrDeadline
				}
				onOpen := func(conn urex.Conn) {
					opened++
					if failure != "expired-open" {
						t.Errorf("unexpected transport publication")
						return
					}
					var ok bool
					e, ok = rt.Endpoint(conn)
					if !ok {
						t.Fatal("missing transport endpoint")
					}
					var err error
					if inbox, err = f.Inbox(e); err != nil {
						t.Fatal(err)
					}
					if err = p.Deadline(e, time.Now().Add(-time.Second)); err != nil {
						t.Fatal(err)
					}
				}
				h := new(urex.ServeMux)
				h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { onOpen(c) })
				h.OnConnect(func(_ context.Context, c urex.Conn) { onOpen(c) })
				h.OnStop(func(context.Context) { stopped++ })
				h.OnError(func(_ context.Context, err error) {
					reported++
					if err != want {
						t.Errorf("error %v, want %v", err, want)
					}
					if e != (urex.Endpoint{}) {
						_, live = p.Local(e)
						_, observed = inbox.Take()
					}
					if tc.stop {
						if err := rt.Shutdown(); err != urex.ErrWouldBlock {
							t.Errorf("shutdown in error callback returned %v", err)
						}
					}
				})
				o := urex.FramedOptions{Residents: 1}
				if failure == "expired-open" {
					o.Messages = 1
				}
				rt, f, p = nativePolicyFixture(t, o, h, func(po *urex.PolicyOptions[int]) {
					switch failure {
					case "ordinary":
						po.Budget.Bytes = 0
					case "control":
						po.ControlReserve.Requests = 0
					case "expired-prepare":
						po.Lifetime = time.Nanosecond
					}
				})
				if side == "accept" {
					_ = lifetimeClient(t, rt)
				} else {
					peer := lifetimePeer(t)
					_, err := rt.Connect("tcp4", peer.Addr().String())
					if failure == "expired-open" {
						if err != nil {
							t.Fatalf("connect submission: %v", err)
						}
					} else if err != want {
						t.Fatalf("connect returned %v, want %v", err, want)
					}
				}
				pollLifetimeUntil(t, rt, func() bool { return p.Stats().Retired != 0 && (!tc.stop || stopped != 0) })
				if tc.stop && stopped != 1 {
					t.Errorf("stop callbacks = %d, want 1", stopped)
				}
				stats := p.Stats()
				wantOpen, wantReports := 0, 1
				var wantExpired uint64
				if want == urex.ErrDeadline {
					wantExpired = 1
				}
				if failure == "expired-open" {
					wantOpen = 1
					if live || observed != urex.ErrDeadline {
						t.Errorf("error callback: live=%t inbox=%v", live, observed)
					}
				} else if side == "connect" && want == urex.ErrWouldBlock {
					wantReports = 0
				}
				if opened != wantOpen || reported != wantReports || stats.Expired != wantExpired ||
					stats.Residents != 0 || stats.Inbound != 0 || stats.Outbound != 0 || stats.Used != (urex.Resources{}) {
					t.Fatalf("opened=%d reported=%d expired=%d residents=%d used=%+v", opened, reported, stats.Expired, stats.Residents, stats.Used)
				}
			})
		}
	}
}
