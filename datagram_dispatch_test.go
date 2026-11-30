// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"net"
	"testing"

	"code.hybscloud.com/urex"
)

func TestPacketCancelDefersCallbackDispatch(t *testing.T) {
	for _, action := range []string{"poll", "shutdown", "stop"} {
		t.Run(action, func(t *testing.T) {
			var rt *urex.Runtime
			logical, released, stopped := 0, 0, 0
			inCallback := false
			o := urex.DatagramOptions{Attempts: true, Records: 1,
				OnAttempt: func(a urex.PacketAttempt) {
					s, ok := a.Observe()
					if !ok || !s.Done || s.Err != urex.ErrClosed {
						t.Errorf("canceled result: %+v, valid=%v", s, ok)
					}
					if s.Released {
						if inCallback {
							t.Error("target completion reentered cancellation callback")
						}
						released++
						if err := a.Return(); err != nil {
							t.Error(err)
						}
						return
					}
					logical++
					inCallback = true
					if err := rt.Poll(); err != urex.ErrWouldBlock {
						t.Errorf("callback Poll: %v", err)
					}
					switch action {
					case "shutdown":
						if err := rt.Shutdown(); err != urex.ErrWouldBlock {
							t.Errorf("callback Shutdown: %v", err)
						}
					case "stop":
						rt.Stop()
					}
					if err := rt.Poll(); err != urex.ErrWouldBlock {
						t.Errorf("second callback Poll: %v", err)
					}
					inCallback = false
				},
			}
			stop := urex.StopMiddleware(func(next urex.Handler) func(context.Context) {
				return func(ctx context.Context) {
					if inCallback {
						t.Error("shutdown reentered cancellation callback")
					}
					stopped++
					next.HandleStop(ctx)
				}
			})
			owner, p, peer, _ := packetFixture(t, "udp4", o, stop)
			rt = owner
			a, err := p.TrySubmit(sealPacket(t, p, peer, []byte("cancel")))
			if err != nil {
				t.Fatal(err)
			}
			if err := a.Cancel(); err != nil {
				t.Fatal(err)
			}
			if logical != 1 {
				t.Fatalf("logical callbacks: %d", logical)
			}
			if action == "poll" {
				if released != 0 || stopped != 0 {
					t.Fatalf("callback advanced runtime: released=%d stopped=%d", released, stopped)
				}
				pollLifetimeUntil(t, rt, func() bool { return released == 1 })
			} else if released != 1 || stopped != 1 || !p.Retired() {
				t.Fatalf("deferred shutdown: released=%d stopped=%d retired=%v", released, stopped, p.Retired())
			}
		})
	}
}

func TestPacketCancelPreservesOuterDispatch(t *testing.T) {
	var rt *urex.Runtime
	var p *urex.Datagrams
	inPacket, released := false, false
	stopped := 0
	o := urex.DatagramOptions{Attempts: true, Records: 1,
		OnPacket: func(v urex.PacketView) {
			inPacket = true
			d, err := p.Borrow(0)
			if err != nil {
				t.Fatal(err)
			}
			packet, err := d.Commit(0, v.Info().DatagramPath)
			if err != nil {
				t.Fatal(err)
			}
			a, err := p.TrySubmit(packet)
			if err != nil {
				t.Fatal(err)
			}
			if err := a.Cancel(); err != nil {
				t.Fatal(err)
			}
			if err := rt.Poll(); err != urex.ErrWouldBlock || stopped != 0 {
				t.Errorf("outer callback lost dispatch: poll=%v stopped=%d", err, stopped)
			}
			inPacket = false
		},
		OnAttempt: func(a urex.PacketAttempt) {
			s, _ := a.Observe()
			if !s.Released {
				if err := rt.Shutdown(); err != urex.ErrWouldBlock {
					t.Errorf("nested Shutdown: %v", err)
				}
				return
			}
			if inPacket {
				t.Error("target completion overtook packet callback")
			}
			released = true
			if err := a.Return(); err != nil {
				t.Error(err)
			}
		},
	}
	stop := urex.StopMiddleware(func(next urex.Handler) func(context.Context) {
		return func(ctx context.Context) {
			if inPacket {
				t.Error("shutdown overtook packet callback")
			}
			stopped++
			next.HandleStop(ctx)
		}
	})
	var peer *net.UDPConn
	var destination *net.UDPAddr
	rt, p, peer, destination = packetFixture(t, "udp4", o, stop)
	if _, err := peer.WriteToUDP(nil, destination); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return stopped == 1 })
	if !released || !p.Retired() {
		t.Fatal("nested cancellation failed to retire")
	}
}

func TestPacketCancelKeepsAcceptanceOnDeferredShutdownError(t *testing.T) {
	var rt *urex.Runtime
	released, reported := false, false
	o := urex.DatagramOptions{Attempts: true, Records: 2,
		OnAttempt: func(a urex.PacketAttempt) {
			s, _ := a.Observe()
			if !s.Released {
				if err := rt.Shutdown(); err != urex.ErrWouldBlock {
					t.Errorf("callback Shutdown: %v", err)
				}
				return
			}
			released = true
			if err := a.Return(); err != nil {
				t.Error(err)
			}
		},
	}
	errors := urex.ErrorMiddleware(func(next urex.Handler) func(context.Context, error) {
		return func(ctx context.Context, err error) {
			if err != urex.ErrDrainTimeout {
				t.Errorf("shutdown error: %v", err)
			}
			reported = true
			next.HandleError(ctx, err)
		}
	})
	owner, p, peer, _ := packetFixture(t, "udp4", o, errors)
	rt = owner
	held := sealPacket(t, p, peer, nil)
	a, err := p.TrySubmit(sealPacket(t, p, peer, []byte("cancel")))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Cancel(); err != nil || !released || !reported || p.Retired() {
		t.Fatalf("accepted cancellation: err=%v released=%v reported=%v retired=%v", err, released, reported, p.Retired())
	}
	if err := held.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil || !p.Retired() {
		t.Fatalf("shutdown retry: %v", err)
	}
}
