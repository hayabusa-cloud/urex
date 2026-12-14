// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"fmt"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/zcall"
)

// These adapters invoke the compiled owner kernels at the host observation
// boundary. They cover the named Lifetime transitions, not kernel correctness
// or every path through Runtime. Native socket tests supply separate evidence.
func TestLifetimeCancellationCorrespondence(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		for _, result := range []int32{0, -int32(zcall.ENOENT), -int32(zcall.EALREADY)} {
			t.Run(fmt.Sprintf("cancel-first=%t/result=%d", cancelFirst, result), func(t *testing.T) {
				f, p, e := nativeState(t)
				p.state.observations = make([]Observation, 8)
				r := f.runtime
				const target, cancel = takt.Token(1001), takt.Token(1002)
				r.routes = newBoundedTokenRouteTable[runtimeCompletionRoute](4)
				r.sends[7].receiving = inputInFlight
				r.closing = make(map[Conn]struct{})
				r.rememberRoute(target, runtimeRouteRecv, 7)
				route, _ := r.routes.Load(target)
				if !r.beginClose(7) {
					t.Fatal("failed to close the reading admission")
				}
				checkReading := func(want bool) {
					t.Helper()
					w := r.snapshotWorld()
					if hasConn(w.ReadingConns, 7) != want || !RuntimeWorldValid(w) {
						t.Fatalf("want reading=%t, got world %+v", want, w)
					}
				}
				checkReading(true)
				before := p.Stats()
				r.cancelStarter = func(takt.Token) (takt.Token, error) { return 0, ErrWouldBlock }
				if submitted, err := r.requestCancel(target, route); submitted || err != ErrWouldBlock || r.routes.Len() != 1 || p.Stats() != before {
					t.Fatal("CancelReject changed target debt or resource accounting")
				}
				if current, ok := r.routes.Load(target); !ok || current != route {
					t.Fatal("CancelReject changed the target route")
				}
				r.cancelStarter = func(takt.Token) (takt.Token, error) { return cancel, nil }
				if submitted, err := r.requestCancel(target, route); !submitted || err != nil || r.routes.Len() != 2 {
					t.Fatal("CancelAccept did not preserve the independent target")
				}
				closed := 0
				r.closeStarter = func(Conn) error { closed++; return nil }
				first, second := target, cancel
				if cancelFirst {
					first, second = cancel, target
				}
				completion := func(tok takt.Token) {
					res := -int32(zcall.ECANCELED)
					if tok == cancel {
						res = result
					}
					r.handleExtCQE(context.Background(), tokenExtCQE(tok, res, 0))
				}
				completion(first)
				checkReading(cancelFirst)
				if advanced, err := r.progressConnClose(context.Background(), 7); advanced || err != nil {
					t.Fatalf("waiting for second CQE: close progress = %t, err = %v", advanced, err)
				}
				if closed != 0 || r.routes.Len() != 1 || p.Stats().Used != before.Used {
					t.Fatal("first CQE released the other request or its storage")
				}
				completion(second)
				checkReading(false)
				if closed == 0 {
					if advanced, err := r.progressConnClose(context.Background(), 7); !advanced || err != nil {
						t.Fatalf("retiring after second CQE: close progress = %t, err = %v", advanced, err)
					}
				}
				if closed != 1 || r.routes.Len() != 0 {
					t.Fatal("settlement did not enable close once")
				}
				// The close boundary invokes these exact owner methods after host
				// settlement; descriptor acquisition/close is outside this adapter.
				f.settled(&f.conns[e.slot])
				p.state.settle(e)
				if p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
					t.Fatal("retirement leaked capacity")
				}
				if s := p.Stats(); s.TargetsSettled != 1 || s.CancelsSettled != 1 || s.ReleasedBlocks != 1 || s.Dropped != 0 {
					t.Fatalf("native counting frontiers: %+v", s)
				}
				// An old, already consumed application observation is a stutter.
				before = p.Stats()
				completion(target)
				if p.Stats() != before || closed != 1 {
					t.Fatal("stale observation altered retired state")
				}
			})
		}
	}
}

func TestLifetimeLoanAndIncarnationCorrespondence(t *testing.T) {
	f, p, e := nativeState(t)
	c := &f.conns[e.slot]
	copy(c.inputs[0].data[:], "old")
	loan, err := (InputChunk{Chunk: framer.Chunk{Data: c.inputs[0].data[:3:3]}, owner: f, endpoint: e, generation: c.inputs[0].generation}).Retain()
	if err != nil {
		t.Fatal(err)
	}
	p.state.depth++
	p.state.stop(e)
	f.settled(c)
	p.state.settle(e)
	if p.Stats().Residents != 1 || string(loan.Data()) != "old" {
		t.Fatal("stop revoked a consumer loan")
	}
	if _, err := p.admit(Admission{Conn: 7}); err != ErrWouldBlock {
		t.Fatal("reused a pinned incarnation")
	}
	if err := loan.Return(); err != nil {
		t.Fatal(err)
	}
	if p.Stats().Residents != 1 {
		t.Fatal("retired inside an outstanding callback")
	}
	p.state.depth--
	p.state.finish()
	if p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
		t.Fatal("return did not retire")
	}
	next, err := p.admit(Admission{Conn: 7})
	if err != nil || next.generation == e.generation {
		t.Fatal("reuse aliased incarnation")
	}
	if err := f.runtime.openEndpoint(7, next); err != nil {
		t.Fatal(err)
	}
	before := p.Stats()
	if err := loan.Return(); err != ErrClosed || p.Stats() != before {
		t.Fatal("old loan credited new incarnation")
	}
	p.state.stop(next)
	f.settled(&f.conns[next.slot])
	p.state.settle(next)
}

// Exercise all 24 discharge orders at the owner transition seam. This is an
// overapproximation of callback/dispatch scheduling, not 24 whole Runtime
// traces. Removing any one discharge must retain the incarnation. Completion
// availability and callback depth are supplied explicitly at the seam.
func TestLifetimeIndependentObligationOrders(t *testing.T) {
	for targetAt := range 4 {
		for cancelAt := range 4 {
			if cancelAt == targetAt {
				continue
			}
			for loanAt := range 4 {
				if loanAt == targetAt || loanAt == cancelAt {
					continue
				}
				t.Run(fmt.Sprintf("target=%d/cancel=%d/loan=%d", targetAt, cancelAt, loanAt), func(t *testing.T) {
					f, p, e := nativeState(t)
					c, r := &f.conns[e.slot], f.runtime
					copy(c.inputs[0].data[:], "held")
					loan, err := (InputChunk{Chunk: framer.Chunk{Data: c.inputs[0].data[:4:4]}, owner: f, endpoint: e, generation: c.inputs[0].generation}).Retain()
					if err != nil {
						t.Fatal(err)
					}
					const target, cancel = takt.Token(1001), takt.Token(1002)
					r.routes = newBoundedTokenRouteTable[runtimeCompletionRoute](4)
					r.sends[7].receiving = inputInFlight
					r.closing = map[Conn]struct{}{7: {}}
					r.rememberRoute(target, runtimeRouteRecv, 7)
					route, _ := r.routes.Load(target)
					r.cancelStarter = func(takt.Token) (takt.Token, error) { return cancel, nil }
					p.state.depth++
					p.state.stop(e)
					f.stop(c)
					if _, err := r.requestCancel(target, route); err != nil {
						t.Fatal(err)
					}
					closed := 0
					r.closeStarter = func(Conn) error { closed++; return nil }
					settled := false
					for step := range 4 {
						switch step {
						case targetAt:
							r.handleExtCQE(context.Background(), tokenExtCQE(target, -int32(zcall.ECANCELED), 0))
						case cancelAt:
							r.handleExtCQE(context.Background(), tokenExtCQE(cancel, 0, 0))
						case loanAt:
							if err := loan.Return(); err != nil {
								t.Fatal(err)
							}
						default:
							p.state.depth--
						}
						if closed == 0 {
							if _, err := r.progressConnClose(context.Background(), 7); err != nil {
								t.Fatal(err)
							}
						}
						if closed > 0 && !settled {
							f.settled(c)
							p.state.settle(e)
							settled = true
						}
						p.state.finish()
						if step < loanAt && string(loan.Data()) != "held" {
							t.Fatal("host or callback settlement revoked the loan")
						}
						if step < 3 {
							if p.Stats().Residents != 1 {
								t.Fatal("retired with an independent obligation outstanding")
							}
							if _, err := p.admit(Admission{Conn: 7}); err != ErrWouldBlock {
								t.Fatal("reused an obligated incarnation")
							}
						}
					}
					if closed != 1 || r.routes.Len() != 0 || p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
						t.Fatal("all independent discharges did not retire exactly once")
					}
				})
			}
		}
	}
}

func TestCompositionSharedCreditClaim(t *testing.T) {
	for _, first := range []int{0, 1} {
		p, err := NewPolicy(PolicyOptions[int]{Residents: 2, Inbound: 2, Reservations: 2,
			ControlReservations: 1, Budget: Resources{Requests: 2}, ControlReserve: Resources{Requests: 1}})
		if err != nil {
			t.Fatal(err)
		}
		var endpoints [2]Endpoint
		for i := range endpoints {
			endpoints[i], err = p.admit(Admission{Conn: Conn(i + 7)})
			if err != nil {
				t.Fatal(err)
			}
		}
		// Both actors may have observed the same free credit. Only the actual
		// owner claim is authoritative; that observation grants no reservation.
		before := p.Stats()
		claim, err := p.Reserve(endpoints[first], Resources{Requests: 1})
		if err != nil || before.Used.Requests != 0 {
			t.Fatal("first claim refused")
		}
		if _, err := p.Reserve(endpoints[1-first], Resources{Requests: 1}); err != ErrWouldBlock || p.Stats().Used.Requests != 1 {
			t.Fatal("stale free-credit observation admitted a second claim")
		}
		for _, e := range endpoints {
			p.state.stop(e)
			p.state.settle(e)
		}
		if p.Stats().Residents != 1 || claim.Return() != nil || p.Stats().Used != (Resources{}) || p.Stats().Residents != 0 {
			t.Fatal("stopped shared-credit owner lost its return obligation")
		}
	}
}
