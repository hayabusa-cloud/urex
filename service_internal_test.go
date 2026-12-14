// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"strconv"
	"testing"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/uring"
)

func TestNativePumpServicesNeighborsUnderPressure(t *testing.T) {
	const residents, quantum, rounds = 3, 2, 3
	p, err := NewPolicy(PolicyOptions[int]{Residents: residents, Inbound: residents,
		Reservations: 16, ControlReservations: residents,
		Budget: Resources{Bytes: 1 << 20, Blocks: 16, Requests: 12}, ControlReserve: Resources{Requests: 6}})
	if err != nil {
		t.Fatal(err)
	}
	var chunks, attempts [residents]int
	f, err := NewFramed(FramedOptions{Residents: residents, Quantum: quantum,
		OnChunk: func(e Endpoint, c InputChunk) {
			if !c.Begin || !c.End || c.Length != 0 {
				t.Fatal("unexpected empty-frame observation")
			}
			chunks[e.slot]++
		}})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{handler: NoopHandler{}, opts: RuntimeOptions{Policy: p, Framed: f},
		sends: make(map[Conn]*connSendState), connBufs: make(map[Conn][]byte)}
	p.state.runtime, f.runtime = r, r
	r.recvStarter = func(conn Conn) error { attempts[int(conn)-7]++; return ErrWouldBlock }
	for i := range residents {
		e, err := p.admit(Admission{Conn: Conn(i + 7)})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.openEndpoint(Conn(i+7), e); err != nil {
			t.Fatal(err)
		}
		c := &f.conns[e.slot]
		c.length = 1
		if i == 0 {
			c.length = rounds * quantum
		}
	}
	for round := 1; round <= rounds; round++ {
		// The split resident decodes once and gets its read at the tail
		// as soon as that quantum drains the last buffered frame.
		f.pumpStart = 1
		if !f.pump(context.Background()) {
			t.Fatal("lost the ready neighbor's progress")
		}
		if chunks != [residents]int{round * quantum, 1, 1} || attempts != [residents]int{round / rounds, round, round} {
			t.Fatalf("round %d: chunks=%v attempts=%v", round, chunks, attempts)
		}
	}
	for i := range f.conns {
		c := &f.conns[i]
		e := c.endpoint
		p.state.stop(e)
		f.settled(c)
		p.state.settle(e)
	}
	if p.Stats().Used != (Resources{}) || p.Stats().Residents != 0 {
		t.Fatal("service fixture did not retire")
	}
}

// Run the whole pressure window on the Runtime.Start goroutine. A nested
// t.Run would move Poll to another goroutine just to scope the cleanup.
func withPumpSupply(t testing.TB, rt *Runtime, free int, idle bool, run func()) {
	t.Helper()
	var available []*uring.ExtSQE
	for slot := rt.ring.ExtSQE(); slot != nil; slot = rt.ring.ExtSQE() {
		if len(available) < free {
			available = append(available, slot)
		} else {
			defer rt.ring.PutExtSQE(slot)
		}
	}
	for _, slot := range available {
		rt.ring.PutExtSQE(slot)
	}
	if len(available) != free {
		t.Fatal("insufficient ordinary contexts for pump fixture")
	}
	if !idle {
		defer holdWriterContext(t, rt)()
	}
	run()
}

// Model an earlier writer whose identity is still outstanding.
func holdWriterContext(t testing.TB, rt *Runtime) func() {
	t.Helper()
	ext := &rt.writeSQE
	if loadToken(ext) != 0 {
		t.Fatal("writer context already busy")
	}
	storeToken(ext, tokenFromContext(uring.PackExtended(ext)))
	return func() { storeToken(ext, 0) }
}

func TestNativePumpSendAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		free int
		idle bool
	}{
		{"busy/none", 0, false}, {"busy/one", 1, false}, {"busy/two", 2, false},
		{"idle/none", 0, true}, {"idle/one", 1, true}, {"idle/two", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			free := tc.free
			h := newNativeWireHarnessMode(t, false, false, func(rt *Runtime) {
				// Leave the initial receive for the same sweep as the queued send.
				rt.recvStarter = func(Conn) error { return ErrWouldBlock }
			})
			rt, f := h.rt, h.rt.opts.Framed
			e := f.conns[0].endpoint
			conn := e.owner.lookup(e).admission.Conn
			received := 0
			f.options.OnChunk = func(Endpoint, InputChunk) { received++ }
			queueNativeByte(t, f, e)
			rt.recvStarter = nil

			withPumpSupply(t, rt, free, tc.idle, func() {
				var wantErr error
				if !tc.idle && free == 0 {
					wantErr = ErrWouldBlock
				}
				if err := rt.Poll(); err != wantErr {
					t.Fatalf("Poll = %v, want %v", err, wantErr)
				}
				w := rt.snapshotWorld()
				reading, sending := hasConn(w.ReadingConns, conn), hasConn(w.SendConns, conn)
				if reading != (free >= 1) || sending != (tc.idle || free >= 2) || h.finished != 0 {
					t.Fatalf("free=%d: reading=%t sending=%t settled=%d", free, reading, sending, h.finished)
				}
				if tc.idle {
					if loadToken(&rt.writeSQE) == 0 {
						t.Fatal("first eligible SEND passed over the idle writer context")
					}
					pollNativeUntil(t, rt, func() bool { return h.finished == 1 })
					if loadToken(&rt.writeSQE) != 0 {
						t.Fatal("receipt settled without returning the writer")
					}
				} else if free == 1 {
					// The refused writer leads the next sweep. The receive
					// completing in that poll cannot take its context back.
					if f.pumpStart != 1 {
						t.Fatalf("next direction = %d, want send", f.pumpStart)
					}
					if n, err := h.peer.Write([]byte{0}); err != nil || n != 1 {
						t.Fatalf("write empty frame = %d, %v", n, err)
					}
					pollNativeUntil(t, rt, func() bool { return received == 1 })
					w = rt.snapshotWorld()
					if hasConn(w.ReadingConns, conn) || !hasConn(w.SendConns, conn) || f.pumpStart != 0 {
						t.Fatalf("lost writer turn, next=%d reading=%v sending=%v", f.pumpStart, w.ReadingConns, w.SendConns)
					}
				}
			})
			pollNativeUntil(t, rt, func() bool { return h.finished == 1 })
			if h.err != nil {
				t.Fatal(h.err)
			}
		})
	}
}

// Each completion returns the only context. The next direction must get it,
// even across zero-supply polls and the wrap from the last writer.
func TestNativePumpSingleCredit(t *testing.T) {
	const residents = 3
	rt, f, _ := newReceiptRuntime(t, residents)
	peers := acceptPumpReaders(t, rt)
	var receipts [residents]Receipt
	for i := range receipts {
		receipts[i] = queueNativeByte(t, f, f.conns[i].endpoint)
	}
	for turn := range 4 * residents { // one header and one payload per writer
		pos := turn % (2 * residents)
		i := pos / 2
		withPumpSupply(t, rt, 0, false, func() {
			if err := rt.Poll(); err != nil && err != ErrWouldBlock {
				t.Fatal(err)
			}
			if f.pumpStart != pos {
				t.Fatalf("turn %d: no supply shifted direction %d to %d", turn, pos, f.pumpStart)
			}
		})
		withPumpSupply(t, rt, 1, false, func() {
			read := pos%2 == 0
			if read {
				if n, err := peers[i].Write([]byte{0}); err != nil || n != 1 {
					t.Fatalf("write empty frame = %d, %v", n, err)
				}
			}
			if err := rt.Poll(); err != nil {
				t.Fatal(err)
			}
			c := &f.conns[i]
			if c.state.isReading() != read || c.records[receipts[i].accepted.slot].host == read ||
				f.pumpStart != (pos+1)%(2*residents) {
				t.Fatalf("turn %d: direction %d was not served in order, next=%d", turn, pos, f.pumpStart)
			}
			for _, done := range collectControlCQEs(t, rt.backend, 1) {
				rt.handleExtCQE(t.Context(), &done)
				if done.Res != 1 {
					t.Fatalf("turn %d: completion=%d", turn, done.Res)
				}
			}
		})
	}
	for i, receipt := range receipts {
		if got, ok := receipt.Observe(); !ok || got != (SendResult{Done: true, Released: true, Written: 1}) {
			t.Fatalf("slot %d: receipt=%+v present=%t", i, got, ok)
		}
		if err := receipt.Return(); err != nil {
			t.Fatal(err)
		}
	}
}

// All three heads stay eligible through a header, a payload and the next
// header. Each grant is separated from the next by a sweep with no writer.
func TestNativePumpFirstRefusal(t *testing.T) {
	const residents = 3
	rt, f, _ := newReceiptRuntime(t, residents)
	rt.recvStarter = func(Conn) error { return ErrWouldBlock }
	var receipts [residents]Receipt
	for range residents {
		e := acceptReceiptPeer(t, rt)
		receipts[e.slot] = queueNativeByte(t, f, e)
	}
	holdSpareContexts(t, rt.backend)
	for round := range 4 {
		for i, receipt := range receipts {
			withPumpSupply(t, rt, 0, false, func() {
				if err := rt.Poll(); err != ErrWouldBlock || f.pumpStart != 2*i {
					t.Fatalf("round %d: Poll=%v, next=%d, want %d", round, err, f.pumpStart, 2*i)
				}
			})
			c := &f.conns[i]
			if err := rt.Poll(); err != nil || !c.records[receipt.accepted.slot].host {
				t.Fatalf("round %d: expected writer %d, Poll=%v", round, i, err)
			}
			for _, done := range collectControlCQEs(t, rt.backend, 1) {
				rt.handleExtCQE(t.Context(), &done)
				if done.Ext != &rt.writeSQE || done.Res != 1 {
					t.Fatalf("round %d: slot %d did not post a one-byte slice on the writer", round, i)
				}
			}
			want := SendResult{}
			if round%2 != 0 {
				want = SendResult{Done: true, Released: true, Written: 1}
			}
			if got, ok := receipt.Observe(); !ok || got != want {
				t.Fatalf("round %d: slot %d receipt=%+v, present=%t, want %+v", round, i, got, ok, want)
			}
			if want.Done {
				if err := receipt.Return(); err != nil {
					t.Fatal(err)
				}
				if round == 1 {
					receipts[i] = queueNativeByte(t, f, c.endpoint)
				}
			}
		}
	}
	if f.pumpStart != 2*(residents-1) || f.readLag != residents-1 {
		t.Fatal("the last writer should leave the first refused read at the front")
	}
}

func acceptPumpReaders(t testing.TB, rt *Runtime) []*sock.NetSocket {
	t.Helper()
	peers := make([]*sock.NetSocket, len(rt.opts.Framed.conns))
	withPumpSupply(t, rt, 0, true, func() {
		for range peers {
			e, peer := acceptReceiptSocket(t, rt)
			peers[e.slot] = peer
		}
	})
	return peers
}

// The reader that just completed can immediately rearm. With one ordinary
// context and no waiting writer, every peer still gets a turn.
func TestNativePumpPreparedReader(t *testing.T) {
	const residents = 3
	rt, f, _ := newReceiptRuntime(t, residents)
	peers := acceptPumpReaders(t, rt)
	for turn := range 2*residents + 1 {
		i := turn % residents
		withPumpSupply(t, rt, 0, true, func() {
			// Decoding the preceding frame can itself count as progress.
			if err := rt.Poll(); err != nil && err != ErrWouldBlock {
				t.Fatal(err)
			}
			if reading := rt.snapshotWorld().ReadingConns; f.pumpStart != 2*i || len(reading) != 0 {
				t.Fatalf("turn %d: no supply, next=%d reading=%v", turn, f.pumpStart, reading)
			}
		})
		withPumpSupply(t, rt, 1, true, func() {
			conn := f.conns[i].endpoint.owner.slots[i].admission.Conn
			if n, err := peers[i].Write([]byte{0}); err != nil || n != 1 {
				t.Fatalf("write empty frame = %d, %v", n, err)
			}
			err := rt.Poll()
			reading := rt.snapshotWorld().ReadingConns
			if err != nil || len(reading) != 1 || !hasConn(reading, conn) || f.pumpStart != 2*((i+1)%residents) {
				t.Fatalf("turn %d: Poll=%v next=%d reading=%v", turn, err, f.pumpStart, reading)
			}
			for _, done := range collectControlCQEs(t, rt.backend, 1) {
				rt.handleExtCQE(t.Context(), &done)
				if done.Res != 1 || f.conns[i].state.isReading() {
					t.Fatalf("turn %d: read=%d phase=%d", turn, done.Res, f.conns[i].state.receiving)
				}
			}
		})
	}
	err := rt.Poll()
	if reading := rt.snapshotWorld().ReadingConns; err != nil || len(reading) != residents || f.pumpStart != 0 {
		t.Fatalf("restored supply: Poll=%v next=%d reading=%v", err, f.pumpStart, reading)
	}
}

// The outer writers remain backlogged. After one ordinary read and one
// reserved write, the middle reader must come before the next writer.
func TestNativePumpMixedReaders(t *testing.T) {
	rt, f, _ := newReceiptRuntime(t, 3)
	peers := acceptPumpReaders(t, rt)
	var receipts [3]Receipt
	for _, i := range []int{0, 2} {
		receipts[i] = queueNativeByte(t, f, f.conns[i].endpoint)
	}
	for turn, step := range []struct {
		free, writer, next int
		reads              [3]bool
	}{
		{1, 0, 2, [3]bool{true, false, false}},
		{1, 2, 4, [3]bool{false, true, false}},
		{2, 2, 1, [3]bool{true, false, true}}, // R0 posts, W0 waits.
		{2, 0, 0, [3]bool{false, true, true}}, // W0 leads, R0 waits at the tail.
	} {
		if turn == 1 {
			withPumpSupply(t, rt, 0, false, func() {
				if err := rt.Poll(); err != nil && err != ErrWouldBlock {
					t.Fatal(err)
				}
				if f.pumpStart != 2 {
					t.Fatalf("a sweep without posts skipped the middle reader, next=%d", f.pumpStart)
				}
			})
		}
		withPumpSupply(t, rt, step.free, true, func() {
			head := &f.conns[step.writer].records[receipts[step.writer].accepted.slot]
			if err := rt.Poll(); err != nil || !head.host || f.pumpStart != step.next {
				t.Fatalf("turn %d: Poll=%v writer=%d posted=%t next=%d", turn, err, step.writer, head.host, f.pumpStart)
			}
			for i, want := range step.reads {
				if f.conns[i].state.isReading() != want {
					t.Fatalf("turn %d: expected reading[%d]=%t", turn, i, want)
				}
				if want {
					if n, err := peers[i].Write([]byte{0}); err != nil || n != 1 {
						t.Fatalf("write empty frame = %d, %v", n, err)
					}
				}
			}
			for _, done := range collectControlCQEs(t, rt.backend, step.free+1) {
				rt.handleExtCQE(t.Context(), &done)
				if done.Res != 1 {
					t.Fatalf("turn %d: completion=%d", turn, done.Res)
				}
			}
		})
	}
	for _, i := range []int{0, 2} {
		if got, ok := receipts[i].Observe(); !ok || got != (SendResult{Done: true, Released: true, Written: 1}) {
			t.Fatalf("writer %d: receipt=%+v present=%t", i, got, ok)
		}
		if err := receipts[i].Return(); err != nil {
			t.Fatal(err)
		}
	}
}

// Every start and relative offset must visit each reader once. With no
// writers, the next sweep starts at the same physical reader.
func TestNativePumpReadOrder(t *testing.T) {
	const n = 3
	rt, f, p := newReceiptRuntime(t, n)
	acceptPumpReaders(t, rt)
	for lag := range n {
		for start := range 2 * n {
			first := ((start+1)/2 + n - lag) % n
			count := 0
			rt.recvStarter = func(conn Conn) error {
				want := p.state.slots[(first+count)%n].admission.Conn
				if conn != want {
					t.Fatalf("start=%d lag=%d read %d: got %d, want %d", start, lag, count, conn, want)
				}
				count++
				return ErrWouldBlock
			}
			f.pumpStart, f.readLag = start, lag
			if f.pump(rt.ctx) || count != n || f.pumpStart != (start+start%2)%(2*n) || f.readLag != lag {
				t.Fatalf("start=%d lag=%d: reads=%d next=%d lag=%d", start, lag, count, f.pumpStart, f.readLag)
			}
		}
	}
	rt.recvStarter = nil
	if err := rt.Poll(); err != nil || len(rt.snapshotWorld().ReadingConns) != n || f.pumpStart != 0 || f.readLag != 0 {
		t.Fatalf("restored capacity: Poll=%v next=%d lag=%d", err, f.pumpStart, f.readLag)
	}
}

// Repeating reserve, shared, reserve used to post W0, R1, W1 forever.
// Each writer has two slices, so two periods also exercise both wraps.
func TestNativePumpInterleavedSupply(t *testing.T) {
	rt, f, _ := newReceiptRuntime(t, 2)
	peers := acceptPumpReaders(t, rt)
	var receipts [2]Receipt
	for i := range receipts {
		receipts[i] = queueNativeByte(t, f, f.conns[i].endpoint)
	}
	for turn, want := range []struct {
		read            bool
		slot, next, lag int
	}{
		{false, 0, 2, 1},
		{true, 0, 3, 1},
		{false, 1, 0, 1},
		{false, 0, 2, 0},
		{true, 1, 3, 0},
		{false, 1, 0, 0},
	} {
		free := 0
		if want.read {
			free = 1
			if n, err := peers[want.slot].Write([]byte{0}); err != nil || n != 1 {
				t.Fatalf("write empty frame = %d, %v", n, err)
			}
		}
		withPumpSupply(t, rt, free, !want.read, func() {
			if err := rt.Poll(); err != nil {
				t.Fatalf("turn %d: Poll=%v", turn, err)
			}
			for i, receipt := range receipts {
				c := &f.conns[i]
				read, sent := c.state.isReading(), c.records[receipt.accepted.slot].host
				if read != (i == want.slot && want.read) || sent != (i == want.slot && !want.read) {
					t.Fatalf("turn %d: slot %d reading=%t sending=%t, want %+v", turn, i, read, sent, want)
				}
			}
			if f.pumpStart != want.next || f.readLag != want.lag {
				t.Fatalf("turn %d: next=%d lag=%d, want %+v", turn, f.pumpStart, f.readLag, want)
			}
			for _, done := range collectControlCQEs(t, rt.backend, 1) {
				rt.handleExtCQE(t.Context(), &done)
				if done.Res != 1 || (done.Ext == &rt.writeSQE) == want.read {
					t.Fatalf("turn %d: completion=%d on reserve=%t", turn, done.Res, done.Ext == &rt.writeSQE)
				}
			}
		})
	}
	for i, receipt := range receipts {
		if got, ok := receipt.Observe(); !ok || got != (SendResult{Done: true, Released: true, Written: 1}) {
			t.Fatalf("writer %d: receipt=%+v present=%t", i, got, ok)
		}
		if err := receipt.Return(); err != nil {
			t.Fatal(err)
		}
	}
}

// With only the reserve, a posted writer yields to the next waiting
// writer while the first refused reader keeps its place.
func TestNativePumpReserveOnly(t *testing.T) {
	rt, f, _ := newReceiptRuntime(t, 3)
	acceptPumpReaders(t, rt)
	a := queueNativeByte(t, f, f.conns[0].endpoint)
	b := queueNativeByte(t, f, f.conns[2].endpoint)
	withPumpSupply(t, rt, 0, true, func() {
		for i, next := range []int{2, 4} {
			slot := 2 * i
			c := &f.conns[slot]
			if err := rt.Poll(); err != nil || c.head < 0 || !c.records[c.head].host || f.pumpStart != next || f.readLag != i+1 {
				t.Fatalf("writer %d: Poll=%v next=%d lag=%d, want %d and %d", slot, err, f.pumpStart, f.readLag, next, i+1)
			}
			for _, done := range collectControlCQEs(t, rt.backend, 1) {
				rt.handleExtCQE(t.Context(), &done)
				if done.Ext != &rt.writeSQE || done.Res != 1 {
					t.Fatalf("writer %d did not post a one-byte header on the reserve", slot)
				}
			}
		}
	})
	pollNativeUntil(t, rt, func() bool {
		x, _ := a.Observe()
		y, _ := b.Observe()
		return x.Released && y.Released
	})
	for _, receipt := range []Receipt{a, b} {
		if err := receipt.Return(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNativePumpSkipsUnpreparedReader(t *testing.T) {
	rt, f, _ := newReceiptRuntime(t, 2)
	rt.recvStarter = func(Conn) error { return ErrWouldBlock }
	acceptReceiptPeer(t, rt)
	acceptReceiptPeer(t, rt)
	// The first reader needs fresh backing before it can use host capacity.
	c := &f.conns[0]
	c.state.receiving = inputIdle
	c.inputs[0].generation = ^uint64(0)
	if err := rt.Poll(); err != ErrWouldBlock || f.pumpStart != 2 || c.state.receiving != inputIdle {
		t.Fatalf("Poll=%v next=%d phase=%d", err, f.pumpStart, c.state.receiving)
	}
}

func TestNativePumpReusedStart(t *testing.T) {
	rt, f, _ := newReceiptRuntime(t, 2)
	rt.recvStarter = func(Conn) error { return ErrWouldBlock }
	acceptReceiptPeer(t, rt)
	acceptReceiptPeer(t, rt)
	if err := f.End(f.conns[0].endpoint, Input); err != nil {
		t.Fatal(err)
	}
	e := f.conns[1].endpoint
	if err := f.End(e, Input); err != nil {
		t.Fatal(err)
	}
	old := queueNativeByte(t, f, e)
	holdSpareContexts(t, rt.backend)
	withPumpSupply(t, rt, 0, false, func() {
		if err := rt.Poll(); err != ErrWouldBlock || f.pumpStart != 3 {
			t.Fatalf("Poll=%v, next=%d, want 3", err, f.pumpStart)
		}
	})
	if err := rt.Close(e.owner.lookup(e).admission.Conn); err != nil {
		t.Fatal(err)
	}
	if got, ok := old.Observe(); !ok || got != (SendResult{Done: true, Released: true, Err: ErrClosed}) {
		t.Fatalf("withdrawn head=%+v, present=%t", got, ok)
	}
	if err := old.Return(); err != nil {
		t.Fatal(err)
	}
	fresh := acceptReceiptPeer(t, rt)
	if fresh.slot != e.slot || fresh == e {
		t.Fatal("expected a new occupant of the saved position")
	}
	other := queueNativeByte(t, f, f.conns[0].endpoint)
	reused := queueNativeByte(t, f, fresh)
	if _, ok := old.Observe(); ok {
		t.Fatal("withdrawn receipt observed the next occupant")
	}
	if err := rt.Poll(); err != nil || !f.conns[1].records[reused.accepted.slot].host || f.pumpStart != 1 {
		t.Fatalf("reused slot missed its turn: Poll=%v, next=%d", err, f.pumpStart)
	}
	pollNativeUntil(t, rt, func() bool {
		a, _ := other.Observe()
		b, _ := reused.Observe()
		return a.Released && b.Released
	})
	for _, receipt := range []Receipt{reused, other} {
		if got, ok := receipt.Observe(); !ok || got != (SendResult{Done: true, Released: true, Written: 1}) {
			t.Fatalf("replacement window receipt=%+v, present=%t", got, ok)
		}
		if err := receipt.Return(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFramedReceiptServiceWindow(t *testing.T) {
	for _, tc := range []struct {
		length int
		slices []int32
	}{
		{0, []int32{1}},
		{1, []int32{1, 1}},
		{8192, []int32{3, 8192}},
		{8193, []int32{3, 8192, 1}},
		{16384, []int32{3, 8192, 8192}},
	} {
		t.Run(strconv.Itoa(tc.length), func(t *testing.T) {
			h := newNativeWireHarnessMode(t, false, false, func(rt *Runtime) {
				rt.recvStarter = func(Conn) error { return ErrWouldBlock }
			})
			rt, f := h.rt, h.rt.opts.Framed
			c := &f.conns[0]
			if err := f.End(c.endpoint, Input); err != nil {
				t.Fatal(err)
			}
			rt.recvStarter = nil
			f.options.OnReceipt = nil
			// Always reserve two blocks. Only the committed prefix needs service.
			d, err := f.Borrow(c.endpoint, 16384)
			if err != nil {
				t.Fatal(err)
			}
			record, err := d.Commit(tc.length)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := f.TrySend(c.endpoint, record)
			if err != nil {
				t.Fatal(err)
			}
			head := &c.records[receipt.accepted.slot]
			// Refuse the first slice with a full SQ and an idle writer.
			count := rt.ring.SQAvailable()
			for range count {
				if _, err := submitBackendOpConcrete(rt.backend, NopOp{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.send(c); err != ErrWouldBlock || head.host || head.offset != 0 || loadToken(&rt.writeSQE) != 0 {
				t.Fatalf("full SQ: send=%v host=%t offset=%d", err, head.host, head.offset)
			}
			for _, done := range collectControlCQEs(t, rt.backend, count) {
				rt.ring.PutExtSQE(done.Ext)
			}
			holdSpareContexts(t, rt.backend)
			offset := 0
			for i, want := range tc.slices {
				withPumpSupply(t, rt, 0, false, func() {
					if err := rt.Poll(); err != ErrWouldBlock || head.host || head.offset != offset {
						t.Fatalf("refused sweep: Poll=%v host=%t offset=%d, want %d", err, head.host, head.offset, offset)
					}
				})
				if err := rt.Poll(); err != nil || !head.host {
					t.Fatalf("admission at %d: Poll=%v host=%t", offset, err, head.host)
				}
				for _, cqe := range collectControlCQEs(t, rt.backend, 1) {
					// Even a completed final SEND needs owner dispatch to settle its receipt.
					if result, ok := receipt.Observe(); !ok || result != (SendResult{}) {
						t.Errorf("before dispatch at %d: receipt=%+v present=%t", offset, result, ok)
					}
					rt.handleExtCQE(t.Context(), &cqe)
					if cqe.Ext != &rt.writeSQE || loadToken(&rt.writeSQE) != 0 {
						t.Fatal("writer was not returned after the slice")
					}
					if cqe.Res != want {
						t.Fatalf("SEND at %d completed %d bytes, want %d", offset, cqe.Res, want)
					}
				}
				offset += int(want)
				expected := SendResult{}
				if i+1 == len(tc.slices) {
					expected = SendResult{Done: true, Released: true, Written: tc.length}
				}
				if result, ok := receipt.Observe(); !ok || result != expected || head.offset != offset {
					t.Fatalf("after %d bytes: receipt=%+v present=%t offset=%d, want %+v", offset, result, ok, head.offset, expected)
				}
			}
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNativeWriterCancellation(t *testing.T) {
	for _, order := range []string{"target first", "control first"} {
		t.Run(order, func(t *testing.T) {
			h := newNativeWireHarnessMode(t, false, true, func(rt *Runtime) {
				rt.recvStarter = func(Conn) error { return ErrWouldBlock }
			})
			rt, f := h.rt, h.rt.opts.Framed
			e := f.conns[0].endpoint
			conn := e.owner.lookup(e).admission.Conn
			f.options.OnReceipt = nil
			receipt := queueNativeByte(t, f, e)
			holdSpareContexts(t, rt.backend)
			if err := rt.Poll(); err != nil {
				t.Fatal(err)
			}
			target := loadToken(&rt.writeSQE)
			send := collectControlCQEs(t, rt.backend, 1)[target]
			if send.Ext != &rt.writeSQE || send.Res != 1 {
				t.Fatal("expected a completed byte on the writer reserve")
			}
			// Close before the owner observes the write. Its receipt can
			// release the payload before the cancellation drops the name.
			if err := rt.Close(conn); err != nil {
				t.Fatal(err)
			}
			control := collectControlCQEs(t, rt.backend, 1)[loadToken(&rt.cancelSQE)]
			if control.Ext != &rt.cancelSQE {
				t.Fatal("cancel did not use its own context")
			}
			first, last := &send, &control
			if order == "control first" {
				first, last = last, first
			}
			rt.handleExtCQE(t.Context(), first)
			want := SendResult{Done: true, Err: ErrClosed}
			if first == &send {
				want.Released, want.Written = true, 1
			}
			if got, ok := receipt.Observe(); !ok || got != want || loadToken(&rt.writeSQE) != target {
				t.Fatalf("first completion: receipt=%+v present=%t, want %+v and a retained writer", got, ok, want)
			}
			rt.handleExtCQE(t.Context(), last)
			want.Released, want.Written = true, 1
			if got, ok := receipt.Observe(); !ok || got != want {
				t.Fatalf("last completion: receipt=%+v present=%t, want %+v", got, ok, want)
			}
			if loadToken(&rt.writeSQE) != 0 || loadToken(&rt.cancelSQE) != 0 || rt.routes.Len() != 0 {
				t.Fatal("last completion did not retire both identities")
			}
			takeRecycled(t, rt.backend)
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func queueEmptyStreamRecord(t *testing.T, stream *ByteStream, e Endpoint) Receipt {
	t.Helper()
	d, err := stream.Borrow(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	record, err := d.Commit(0)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := stream.TrySend(e, record)
	if err != nil {
		t.Fatal(err)
	}
	return empty
}

// A local completion, a front read refusal and a waiting writer can all
// occur without a single post. In that case the reader keeps its turn.
func TestByteStreamEmptyHeadKeepsFrontReader(t *testing.T) {
	stream, err := NewByteStream(ByteStreamOptions{Residents: 2, Blocks: 1, Records: 1})
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultRuntimeOptions()
	opts.Stream = stream
	rt, _ := newReceiptOwner(t, 2, opts)
	acceptPumpReaders(t, rt)
	f := stream.storage
	e := f.conns[0].endpoint
	empty := queueEmptyStreamRecord(t, stream, e)
	waiting := queueNativeByte(t, f, f.conns[1].endpoint)
	withPumpSupply(t, rt, 0, false, func() {
		if err := rt.Poll(); err != nil || f.pumpStart != 0 || f.readLag != 0 || f.conns[0].state.receiving != inputPrepared {
			t.Fatalf("local completion: Poll=%v next=%d phase=%d", err, f.pumpStart, f.conns[0].state.receiving)
		}
		if got, ok := empty.Observe(); !ok || got != (SendResult{Done: true, Released: true}) {
			t.Fatalf("empty receipt=%+v present=%t", got, ok)
		}
		if got, ok := waiting.Observe(); !ok || got != (SendResult{}) || f.conns[1].records[waiting.accepted.slot].host {
			t.Fatalf("waiting receipt=%+v present=%t", got, ok)
		}
	})
	if err := empty.Return(); err != nil {
		t.Fatal(err)
	}
	pollNativeUntil(t, rt, func() bool {
		result, _ := waiting.Observe()
		return result.Released
	})
	if err := waiting.Return(); err != nil {
		t.Fatal(err)
	}
}

func TestByteStreamEmptyHeadServiceWindow(t *testing.T) {
	for freeAt, name := range []string{"context on first visit", "context on second visit"} {
		t.Run(name, func(t *testing.T) {
			h := newNativeWireHarnessMode(t, false, true, nil)
			rt, stream := h.rt, h.rt.opts.Stream
			c := &stream.storage.conns[0]
			stream.storage.options.OnReceipt = nil
			stream.storage.pumpStart = 1 // The trailing read must not visit the successor.
			empty := queueEmptyStreamRecord(t, stream, c.endpoint)
			next := queueNativeByte(t, stream.storage, c.endpoint)
			holdSpareContexts(t, rt.backend)

			for visit := range 2 {
				withPumpSupply(t, rt, 0, visit == freeAt, func() {
					var wantErr error
					if visit == 1 && visit != freeAt {
						wantErr = ErrWouldBlock
					}
					if err := rt.Poll(); err != wantErr {
						t.Fatalf("Poll = %v, want %v", err, wantErr)
					}
					if got, ok := empty.Observe(); !ok || got != (SendResult{Done: true, Released: true}) {
						t.Fatalf("empty receipt = %+v, present=%t", got, ok)
					}
					if posted := c.records[next.accepted.slot].host; posted != (visit == 1 && visit == freeAt) {
						t.Fatalf("successor posted = %t on visit %d", posted, visit+1)
					}
				})
			}
			pollNativeUntil(t, rt, func() bool {
				result, _ := next.Observe()
				return result.Released
			})
			if got, ok := next.Observe(); !ok || got != (SendResult{Done: true, Released: true, Written: 1}) {
				t.Fatalf("successor receipt = %+v, present=%t", got, ok)
			}
			var wire [1]byte
			if n, err := h.peer.Read(wire[:]); err != nil || n != 1 || wire[0] != 'x' {
				t.Fatalf("peer read %d bytes %q, err=%v", n, wire, err)
			}
			if err := empty.Return(); err != nil {
				t.Fatal(err)
			}
			if err := next.Return(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
