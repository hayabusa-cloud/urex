// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"runtime"
	"testing"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

// This fixture isolates owner/storage transitions; real socket refinements are
// exercised separately by native_test.go on the required Linux host.
func nativeState(t *testing.T) (*Framed, *Policy[int], Endpoint) {
	return nativeStateOptions(t, FramedOptions{Residents: 1, Blocks: 4, Records: 4})
}

func nativeStateOptions(t *testing.T, o FramedOptions) (*Framed, *Policy[int], Endpoint) {
	t.Helper()
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, Reservations: 32, ControlReservations: 1,
		Budget: Resources{Bytes: 1 << 20, Blocks: 64, Records: 16, Spans: 64, Requests: 4, Receipts: 4, Waiters: 16}, ControlReserve: Resources{Requests: 2}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFramed(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{handler: NoopHandler{}, opts: RuntimeOptions{Policy: p, Framed: f}, sends: make(map[Conn]*connSendState), connBufs: make(map[Conn][]byte)}
	p.state.runtime = r
	if o.AssemblyTimeout > 0 {
		p.state.assemblyDeadlines()
	}
	f.runtime = r
	e, err := p.admit(Admission{Conn: 7})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.openEndpoint(7, e); err != nil {
		t.Fatal(err)
	}
	return f, p, e
}

func TestNativeStorageLoansAndReceiptOrders(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		f, p, e := nativeState(t)
		d, err := f.Borrow(e, 9000)
		if err != nil {
			t.Fatal(err)
		}
		c, r := d.lookup(frameDraft)
		if &d.Bytes(0)[0] != &c.blocks[r.blocks[0]][0] || &d.Bytes(1)[0] != &c.blocks[r.blocks[1]][0] {
			t.Fatal("draft copied provider backing")
		}
		record, err := d.Commit(9000)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := f.TrySend(e, record)
		if err != nil {
			t.Fatal(err)
		}
		r.host = true
		if cancel {
			f.stop(c)
			s, _ := receipt.Observe()
			if !s.Done || s.Released || s.Err != ErrClosed {
				t.Fatal("stop released a host loan")
			}
			if receipt.Return() != ErrWouldBlock {
				t.Fatal("returned live host loan")
			}
			f.written(c, &uring.CQEView{Res: 10})
		} else {
			// Ordinary host settlement can free backing before outcome publication.
			r.host = false
			f.releaseBlocks(c, r)
			s, _ := receipt.Observe()
			if s.Done || !s.Released {
				t.Fatal("release inferred outcome")
			}
			if receipt.Return() != ErrWouldBlock {
				t.Fatal("returned unresolved receipt")
			}
			r.offset = r.headerLen + r.length
			f.complete(c, nil)
		}
		s, ok := receipt.Observe()
		if !ok || !s.Done || !s.Released {
			t.Fatal("receipt not settled")
		}
		if err := receipt.Return(); err != nil {
			t.Fatal(err)
		}
		p.state.stop(e)
		f.settled(c)
		p.state.settle(e)
		if p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
			t.Fatal("native charge leaked")
		}
	}
}

func TestNativePartialFrameKeepsSuffix(t *testing.T) {
	f, _, e := nativeState(t)
	d, _ := f.Borrow(e, 9000)
	record, _ := d.Commit(9000)
	receipt, _ := f.TrySend(e, record)
	c := &f.conns[e.slot]
	r := &c.records[c.head]
	for _, n := range []int{1, 2, 4000, 4192, 808} {
		r.host = true
		before := r.offset
		f.written(c, &uring.CQEView{Res: int32(n)})
		if r.offset != before+n {
			t.Fatal("partial write lost progress")
		}
	}
	s, ok := receipt.Observe()
	if !ok || !s.Done || !s.Released || s.Written != 9000 {
		t.Fatalf("partial result %+v", s)
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeStoppedSendPreservesTargetProgress(t *testing.T) {
	for _, test := range []struct {
		name    string
		prefix  []int32
		late    int32
		written int
	}{
		{"header", nil, 1, 0},
		{"partial-header", []int32{1}, 2, 0},
		{"first-payload", []int32{3}, 4000, 4000},
		{"partial-payload", []int32{3, 4000}, 4192, 8192},
		{"final-payload", []int32{3, 8192}, 808, 9000},
		{"cancelled", []int32{3, 4000}, -int32(zcall.ECANCELED), 4000},
		{"zero", []int32{3, 4000}, 0, 4000},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, p, e := nativeState(t)
			d, _ := f.Borrow(e, 9000)
			record, _ := d.Commit(9000)
			receipt, _ := f.TrySend(e, record)
			c := &f.conns[e.slot]
			r := &c.records[c.head]
			for _, n := range test.prefix {
				r.host = true
				f.written(c, &uring.CQEView{Res: n})
			}
			var notices [2]SendResult
			count := 0
			f.options.OnReceipt = func(x Receipt) { notices[count], _ = x.Observe(); count++ }
			r.host = true
			p.state.stop(e)
			f.stop(c)
			if count != 1 || !notices[0].Done || notices[0].Released || notices[0].Err != ErrClosed {
				t.Fatalf("stop notification: %v", notices)
			}
			if err := receipt.Return(); err != ErrWouldBlock {
				t.Fatalf("returned host-owned storage: %v", err)
			}
			f.written(c, &uring.CQEView{Res: test.late})
			result, ok := receipt.Observe()
			if !ok || !result.Done || !result.Released || result.Err != ErrClosed || result.Written != test.written {
				t.Fatalf("settled receipt: %+v, want Written=%d with ErrClosed", result, test.written)
			}
			if count != 2 || notices[1] != result {
				t.Fatalf("release notification lost progress: %v", notices)
			}
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
			f.settled(c)
			p.state.settle(e)
			if p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
				t.Fatal("stopped send retained capacity")
			}
		})
	}
}

func TestNativeFreshAndReusedStorageAllocations(t *testing.T) {
	f, p, e := nativeState(t)
	cycle := func() {
		d, err := f.Borrow(e, 9000)
		if err != nil {
			panic(err)
		}
		r, err := d.Commit(9000)
		if err != nil {
			panic(err)
		}
		x, err := f.TrySend(e, r)
		if err != nil {
			panic(err)
		}
		c := &f.conns[e.slot]
		c.records[c.head].offset = 9003
		f.complete(c, nil)
		if err := x.Return(); err != nil {
			panic(err)
		}
	}
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	cycle()
	runtime.ReadMemStats(&b)
	if b.Mallocs != a.Mallocs {
		t.Fatalf("first provisioned cycle allocated %d", b.Mallocs-a.Mallocs)
	}
	if n := testing.AllocsPerRun(1000, cycle); n != 0 {
		t.Fatalf("reused cycle allocated %v", n)
	}
	if p.Stats().Used.Records != 0 {
		t.Fatal("record capacity leaked")
	}
}

func TestNativeBoundedRoutesAgainstMap(t *testing.T) {
	table := newBoundedTokenRouteTable[int](64)
	model := make(map[takt.Token]int)
	x := uint64(1)
	for step := range 10000 {
		x = x*6364136223846793005 + 1442695040888963407
		token := takt.Token((x>>32)%64 + 1)
		if x&1 == 0 {
			table.Store(token, step)
			model[token] = step
		} else {
			table.Delete(token)
			delete(model, token)
		}
		if table.Len() != len(model) {
			t.Fatal("route count diverged")
		}
		for key := takt.Token(1); key <= 64; key++ {
			got, ok := table.Load(key)
			want, present := model[key]
			if ok != present || ok && got != want {
				t.Fatalf("route %d diverged at %d", key, step)
			}
		}
	}
	table.Clear()
	if table.Len() != 0 {
		t.Fatal("route clear")
	}
	if n := testing.AllocsPerRun(1000, func() {
		for i := range 64 {
			table.Store(takt.Token(i+1), i)
		}
		for i := range 64 {
			table.Delete(takt.Token(i + 1))
		}
	}); n != 0 {
		t.Fatalf("fixed routes allocated %v", n)
	}
}
