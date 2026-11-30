// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"runtime"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

// The native socket supplies the EOF. Internal inputEnd only synchronizes the
// external Take with that observation; acquisition and ownership use the API.
func TestInboxEndDispatchRetainsTakenMessage(t *testing.T) {
	var rt *Runtime
	inNotice := false
	notices, drainErrors, stopped := 0, 0, 0
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, Reservations: 16, ControlReservations: 1,
		Budget: Resources{Bytes: 1 << 20, Blocks: 64, Records: 16, Spans: 64, Requests: 4, Receipts: 8, Waiters: 16}, ControlReserve: Resources{Requests: 2}})
	if err != nil {
		t.Fatal(err)
	}
	// Leave one message credit for the receive that observes EOF while the
	// first message remains queued.
	f, err := NewFramed(FramedOptions{Residents: 1, Messages: 2,
		OnEnd: func(_ Endpoint, direction Direction) {
			if direction != Input {
				return
			}
			inNotice = true
			notices++
			if err := rt.Poll(); err != ErrWouldBlock {
				t.Errorf("OnEnd Poll: %v", err)
			}
			if err := rt.Shutdown(); err != ErrWouldBlock {
				t.Errorf("OnEnd Shutdown: %v", err)
			}
			inNotice = false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := new(ServeMux)
	h.OnError(func(_ context.Context, err error) {
		if inNotice || err != ErrDrainTimeout {
			t.Errorf("shutdown error during notice=%v: %v", inNotice, err)
		}
		drainErrors++
	})
	h.OnStop(func(context.Context) { stopped++ })
	opts := DefaultRuntimeOptions()
	opts.Policy, opts.Framed = p, f
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	rt, err = NewRuntime(h, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pair[1].Close() })
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	rt.onAccept(context.Background(), &uring.CQEView{Res: pair[0].FD().Raw(), Flags: uring.IORING_CQE_F_MORE}, -1)
	e := f.conns[0].endpoint
	if n, err := pair[1].Write([]byte{1, 'x'}); n != 2 || err != nil {
		t.Fatalf("peer write: %d, %v", n, err)
	}
	if err := pair[1].Shutdown(zcall.SHUT_WR); err != nil {
		t.Fatal(err)
	}
	var backoff iox.Backoff
	backoff.SetMax(100 * time.Microsecond)
	due := time.Now().Add(2 * time.Second)
	for !f.conns[0].inputEnd {
		if !time.Now().Before(due) {
			t.Fatal("EOF was not observed")
		}
		if err := rt.Poll(); err == ErrWouldBlock {
			backoff.Wait()
		} else if err != nil {
			t.Fatal(err)
		} else {
			backoff.Reset()
		}
	}
	if notices != 0 {
		t.Fatal("EOF overtook the queued message")
	}
	q, _ := f.Inbox(e)
	m, err := q.Take()
	if err != nil || m.Len() != 1 || string(m.Bytes(0)) != "x" || notices != 1 || drainErrors != 1 || stopped != 0 {
		t.Fatalf("Take after shutdown request: err=%v len=%d notices=%d drain=%d stopped=%d", err, m.Len(), notices, drainErrors, stopped)
	}
	if err := m.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil || stopped != 1 || p.Stats().Residents != 0 {
		t.Fatalf("shutdown retry: %v, stopped=%d residents=%d", err, stopped, p.Stats().Residents)
	}
}

// These isolate the provisioned notification transitions, without transport
// setup or shutdown. Real-kernel callback/lifetime tests cover their integration.
func TestNativeEndDispatchAllocations(t *testing.T) {
	notices := 0
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1,
		OnEnd: func(Endpoint, Direction) { notices++ },
	})
	c := &f.conns[e.slot]
	c.inputEnd = true
	cycle := func() { c.inputNoticed = false; f.endNotice(c, Input) }
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	cycle()
	runtime.ReadMemStats(&after)
	if after.Mallocs != before.Mallocs {
		t.Fatalf("fresh end notification allocations: %d", after.Mallocs-before.Mallocs)
	}
	if n := testing.AllocsPerRun(100, cycle); n != 0 {
		t.Fatalf("reused end notification allocations: %v", n)
	}
	if notices != 102 {
		t.Fatalf("notifications: %d", notices)
	}
}

func TestPolicyFailureDispatchAllocations(t *testing.T) {
	reported := 0
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1})
	if err != nil {
		t.Fatal(err)
	}
	h := new(ServeMux)
	h.OnError(func(context.Context, error) { reported++ })
	p.state.runtime = &Runtime{opts: RuntimeOptions{Policy: p}, handler: h}
	cycle := func() {
		e, err := p.admit(Admission{Conn: 7})
		if err != nil {
			panic(err)
		}
		p.state.abort(e, ErrPolicyGuard)
		p.state.settle(e)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	cycle()
	runtime.ReadMemStats(&after)
	if after.Mallocs != before.Mallocs {
		t.Fatalf("fresh policy rejection allocations: %d", after.Mallocs-before.Mallocs)
	}
	if n := testing.AllocsPerRun(100, cycle); n != 0 {
		t.Fatalf("reused policy rejection allocations: %v", n)
	}
	if reported != 102 || p.Stats().Residents != 0 {
		t.Fatalf("reported=%d residents=%d", reported, p.Stats().Residents)
	}
}
