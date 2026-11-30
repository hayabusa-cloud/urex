// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"testing"
	"time"

	"code.hybscloud.com/iox"
)

func queueNativeByte(t *testing.T, f *Framed, e Endpoint) Receipt {
	t.Helper()
	draft, err := f.Borrow(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	draft.Bytes(0)[0] = 'x'
	record, err := draft.Commit(1)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := f.TrySend(e, record)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func pollNativeUntil(t *testing.T, rt *Runtime, ready func() bool) {
	t.Helper()
	var backoff iox.Backoff
	deadline := time.Now().Add(2 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("native operation did not settle")
		}
		if err := rt.Poll(); err == ErrWouldBlock {
			backoff.Wait()
		} else if err != nil {
			t.Fatal(err)
		} else {
			backoff.Reset()
		}
	}
}

type policyAtExpirySweep struct {
	RuntimePolicy
	afterSample func()
}

func (p *policyAtExpirySweep) policyState() *policyState {
	if f := p.afterSample; f != nil {
		p.afterSample = nil
		f()
	}
	return p.RuntimePolicy.policyState()
}

func TestRuntimePollNativeSendDeadline(t *testing.T) {
	h := newNativeWireHarness(t, false)
	rt, f := h.rt, h.rt.opts.Framed
	e := f.conns[0].endpoint
	p := rt.opts.Policy.(*Policy[int])
	f.options.OnReceipt = nil
	receipt := queueNativeByte(t, f, e)
	t.Run("submission pressure", func(t *testing.T) {
		holdSpareContexts(t, rt.backend)
		err := rt.Poll()
		result, ok := receipt.Observe()
		if err != ErrWouldBlock || !ok || result.Done || result.Released {
			t.Fatalf("Poll = %v, receipt = %+v (present %t)", err, result, ok)
		}
	})

	// Poll has already sampled the clock for its expiry sweep. The send
	// frontier must observe the later deadline and report the resulting abort.
	rt.opts.Policy = &policyAtExpirySweep{RuntimePolicy: p, afterSample: func() {
		due := time.Now().Add(time.Millisecond)
		if err := p.Deadline(e, due); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(due))
	}}
	err := rt.Poll()
	rt.opts.Policy = p
	result, ok := receipt.Observe()
	returnErr := receipt.Return()
	if err != nil || !ok || !result.Done || !result.Released || !errors.Is(result.Err, ErrClosed) || returnErr != nil {
		t.Fatalf("Poll = %v, receipt = %+v (present %t), Return = %v", err, result, ok, returnErr)
	}
	if stats := p.Stats(); stats.Expired != 1 || stats.Stopped != 1 {
		t.Fatalf("deadline counters = %+v", stats)
	}
}

func TestRuntimePollNativeReceiveRearm(t *testing.T) {
	h := newNativeWireHarness(t, false)
	rt, f := h.rt, h.rt.opts.Framed
	e := f.conns[0].endpoint
	conn := e.owner.lookup(e).admission.Conn
	f.options.OnChunk = nil
	rt.recvStarter = func(Conn) error { return ErrWouldBlock }
	if n, err := h.peer.Write([]byte{1, 'x'}); n != 2 || err != nil {
		t.Fatalf("write = %d, %v", n, err)
	}
	pollNativeUntil(t, rt, func() bool { return !rt.isReading(conn) })
	if err := rt.Poll(); err != ErrWouldBlock {
		t.Fatalf("receive rearm under pressure = %v", err)
	}
	rt.recvStarter = func(Conn) error { return ErrClosed }
	if err := rt.Poll(); err != nil {
		t.Fatalf("terminal receive rearm = %v", err)
	}
	if stats := rt.opts.Policy.(*Policy[int]).Stats(); stats.Stopped != 1 {
		t.Fatalf("stop count = %d, want 1", stats.Stopped)
	}
}

func TestRuntimePollInitialNativeReceive(t *testing.T) {
	for _, tc := range []struct {
		name          string
		raw, endInput bool
	}{
		{"framed", false, false}, {"stream", true, false},
		{"framed-ended", false, true}, {"stream-ended", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var conn Conn
			calls := 0
			h := newNativeWireHarnessMode(t, false, tc.raw, func(rt *Runtime) {
				mux := new(ServeMux)
				mux.OnAccept(func(_ context.Context, accepted Conn, _ Listener) {
					conn = accepted
					if tc.endInput {
						e, _ := rt.Endpoint(conn)
						if err := rt.opts.Framed.End(e, Input); err != nil {
							t.Fatal(err)
						}
					}
				})
				rt.handler = mux
				rt.recvStarter = func(Conn) error { calls++; return ErrWouldBlock }
			})
			rt := h.rt
			checkWorld := func(reading bool) {
				t.Helper()
				if _, pending := rt.pendingRecv[conn]; pending || rt.isReading(conn) != reading || !RuntimeWorldValid(rt.snapshotWorld()) {
					t.Fatalf("pending=%t reading=%t, want only reading=%t", pending, rt.isReading(conn), reading)
				}
			}
			checkWorld(false)
			if tc.endInput {
				if err := rt.Poll(); err != ErrWouldBlock || calls != 0 {
					t.Fatalf("ended input: Poll=%v attempts=%d", err, calls)
				}
				e, _ := rt.Endpoint(conn)
				d, err := rt.opts.Framed.Borrow(e, 0)
				if err != nil || d.Abort() != nil {
					t.Fatal("output must remain usable after input ends", err)
				}
				checkWorld(false)
				return
			}
			if calls != 1 {
				t.Fatalf("initial attempts=%d", calls)
			}
			if err := rt.Poll(); err != ErrWouldBlock || calls != 2 {
				t.Fatalf("pressure: Poll=%v attempts=%d", err, calls)
			}
			checkWorld(false)
			rt.recvStarter = nil
			if err := rt.Poll(); err != nil {
				t.Fatalf("receive admission: Poll=%v", err)
			}
			checkWorld(true)
			if err := rt.Poll(); err != ErrWouldBlock {
				t.Fatalf("idle with receive in flight: Poll=%v", err)
			}
			checkWorld(true)
		})
	}
}

func TestRuntimePollDeferredShutdownRetainsReceipt(t *testing.T) {
	h := newNativeWireHarness(t, false)
	rt, f := h.rt, h.rt.opts.Framed
	var notified Receipt
	f.options.OnReceipt = func(r Receipt) {
		notified = r
		if err := rt.Shutdown(); err != ErrWouldBlock {
			t.Errorf("callback Shutdown = %v", err)
		}
	}
	receipt := queueNativeByte(t, f, f.conns[0].endpoint)
	t.Cleanup(func() {
		if result, ok := receipt.Observe(); ok && result.Released {
			_ = receipt.Return()
		}
	})
	pollNativeUntil(t, rt, func() bool { return notified == receipt && rt.routes.Len() == 0 })
	if err := rt.Poll(); err != ErrWouldBlock {
		t.Fatalf("Poll with only the caller's receipt outstanding = %v", err)
	}
	if w := rt.snapshotWorld(); !w.Stopping || w.Stopped || !RuntimeWorldValid(w) {
		t.Fatal("runtime did not retain a valid stopping world")
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Poll(); err != nil || !rt.stopComplete {
		t.Fatalf("Poll after receipt return = %v, stopped = %t", err, rt.stopComplete)
	}
}

func TestRuntimeWorldNativeSend(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     bool
		closing bool
	}{
		{"framed", false, false}, {"framed closing", false, true},
		{"byte stream", true, false}, {"byte stream closing", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newNativeWireHarnessMode(t, false, tc.raw, nil)
			rt, f := h.rt, h.rt.opts.Framed
			e := f.conns[0].endpoint
			conn := e.owner.lookup(e).admission.Conn
			check := func(stage string, sending bool) {
				t.Helper()
				w := rt.snapshotWorld()
				hasRoute := false
				for _, route := range w.Routes {
					if route.Kind == RuntimeRouteSend && route.Conn == conn {
						hasRoute = true
					}
				}
				if !RuntimeWorldValid(w) || hasConn(w.SendConns, conn) != sending || hasRoute != sending {
					t.Errorf("%s: SendConns = %v, routes = %v, want sending %t and a valid world", stage, w.SendConns, w.Routes, sending)
				}
			}
			f.options.OnReceipt = nil
			receipt := queueNativeByte(t, f, e)
			check("queued", false)
			if err := rt.Poll(); err != nil {
				t.Fatal(err)
			}
			check("submitted", true)
			if tc.closing {
				if err := rt.Close(conn); err != nil {
					t.Fatal(err)
				}
				check("closing with host loan", true)
			}
			pollNativeUntil(t, rt, func() bool {
				result, ok := receipt.Observe()
				if !ok {
					t.Fatal("receipt disappeared before return")
				}
				return result.Released
			})
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
			check("settled", false)
		})
	}
}
