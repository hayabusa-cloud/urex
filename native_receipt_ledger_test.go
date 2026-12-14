// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

// FramedQueueBlocksForTest snapshots the physical blocks of live receipts.
// The returned reader observes the same resident's reusable IDs in push order.
func FramedQueueBlocksForTest(f *Framed, e Endpoint, receipts []Receipt) ([][]int, func() []int) {
	c := &f.conns[e.slot]
	blocks := make([][]int, len(receipts))
	for i, receipt := range receipts {
		r := &c.records[receipt.accepted.slot]
		blocks[i] = slices.Clone(r.blocks[:r.count])
	}
	return blocks, func() []int { return slices.Clone(c.free[:c.freeN]) }
}

func TestFramedCommitPrefix(t *testing.T) {
	f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Blocks: 2, Records: 3})
	c := &f.conns[e.slot]
	initial := p.state.used
	// Every legal committed length and every attainable original block count.
	for blocks, size := range []int{0, 8192, 16384} {
		for length := 0; length <= size; length++ {
			d, err := f.Borrow(e, size)
			if err != nil {
				t.Fatal(err)
			}
			rec, err := d.Commit(length)
			if err != nil {
				t.Fatal(err)
			}
			r := &c.records[rec.sealed.slot]
			header := []byte{byte(length)}
			if length >= 254 {
				header = []byte{254, byte(length >> 8), byte(length)}
			}
			if r.length != length || !slices.Equal(header, r.header[:r.headerLen]) ||
				r.count != blocks || c.freeN != 2-blocks || p.state.used.Blocks != initial.Blocks+blocks {
				t.Fatalf("borrow %d, commit %d: header %x, length %d, held %d, free %d, charged %d",
					size, length, r.header[:r.headerLen], r.length, r.count, c.freeN, p.state.used.Blocks-initial.Blocks)
			}
			if err := rec.Return(); err != nil || p.state.used != initial {
				t.Fatalf("return after commit %d from %d: %v, used %+v", length, size, err, p.state.used)
			}
		}
	}
	// These three records have the same wire header. The caller can still
	// distinguish their original sizes using ordinary one-block borrows.
	for blocks, size := range []int{0, 8192, 16384} {
		d, err := f.Borrow(e, size)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Commit(size + 1); err != ErrInvalidParam {
			t.Fatalf("oversized commit: %v", err)
		}
		rec, err := d.Commit(0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Commit(0); err != ErrClosed {
			t.Fatalf("sealed draft: %v", err)
		}
		var probes []Draft
		for range 2 - blocks {
			other, err := f.Borrow(e, 1)
			if err != nil {
				t.Fatalf("borrow after zero-byte commit from %d: %v", size, err)
			}
			probes = append(probes, other)
		}
		if _, err := f.Borrow(e, 1); err != ErrWouldBlock {
			t.Fatalf("exhausted output backing: %v", err)
		}
		for _, other := range probes {
			if err := other.Abort(); err != nil {
				t.Fatal(err)
			}
		}
		if err := rec.Return(); err != nil || p.state.used != initial {
			t.Fatalf("return after capacity probe: %v, used %+v", err, p.state.used)
		}
	}
}

func TestFramedPreparationStorage(t *testing.T) {
	const top = ^uint64(0)
	for _, cut := range []string{"prepared", "ordinary-pressure", "control-pressure", "ordinary-wrap", "control-wrap"} {
		t.Run(cut, func(t *testing.T) {
			p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, Reservations: 5, ControlReservations: 2,
				Budget: Resources{Bytes: 16384, Blocks: 2, Requests: 4}, ControlReserve: Resources{Requests: 2}})
			if err != nil {
				t.Fatal(err)
			}
			f, err := NewFramed(FramedOptions{Residents: 1, Records: 3, Blocks: 2, InputBlocks: 2})
			if err != nil {
				t.Fatal(err)
			}
			e, err := p.admit(Admission{Conn: -1})
			if err != nil {
				t.Fatal(err)
			}
			s := &p.state
			i, j := s.ordinaryFree, s.controlFree
			if i != 4 || j != 1 {
				t.Fatalf("constructor heads ordinary=%d control=%d", i, j)
			}
			ordinary, control := s.claims[i], s.claims[j]
			switch cut {
			case "ordinary-pressure":
				s.budget.Bytes--
			case "control-pressure":
				s.controlReserve.Requests--
				s.claims[i].generation = top - 1
			case "ordinary-wrap":
				s.claims[i].generation = top
			case "control-wrap":
				s.claims[j].generation = top
			}
			err = f.prepare(e)
			c := &f.conns[e.slot]
			if cut == "prepared" {
				backing := Resources{Bytes: 16384, Blocks: 2, Requests: 2}
				if err != nil || c.endpoint != e || c.inputCharge != (Reservation{s, i, 1}) ||
					c.controlCharge != (Reservation{s, j, 1}) || s.used != backing || s.controlUsed != (Resources{Requests: 2}) ||
					s.slots[e.slot].claims != 2 || c.record != 0 || c.head != -1 || c.tail != -1 || c.loans != 0 ||
					c.freeN != 2 || !slices.Equal(c.free, []int{0, 1}) {
					t.Fatalf("prepared endpoint, reservations or empty queue differ: %v", err)
				}
				for k, record := range c.records {
					next := k + 1
					if next == len(c.records) {
						next = -1
					}
					if record != (frameRecord{next: next}) {
						t.Fatalf("cold record %d differs", k)
					}
				}
				return
			}
			if err != ErrWouldBlock || c.endpoint != (Endpoint{}) || s.used != (Resources{}) ||
				s.controlUsed != (Resources{}) || s.slots[e.slot].claims != 0 {
				t.Fatalf("refusal published a resident or retained charges: %v", err)
			}
			ordinaryHead, controlHead := i, j
			switch cut {
			case "control-pressure":
				ordinary.generation = top
			case "ordinary-wrap":
				ordinaryHead = ordinary.next
			case "control-wrap":
				ordinary.generation = 1
				controlHead = control.next
			}
			if s.ordinaryFree != ordinaryHead || s.controlFree != controlHead || s.claims[i] != ordinary || s.claims[j] != control {
				t.Fatalf("refusal changed the wrong head or generation: ordinary=%+v control=%+v", s.claims[i], s.claims[j])
			}
			if cut == "control-pressure" {
				// The ordinary budget was fully restored. Its returned head has one fewer incarnation.
				if _, err := p.Reserve(e, Resources{}); err != ErrWouldBlock || s.ordinaryFree != ordinary.next {
					t.Fatalf("last generation should quarantine the returned head: %v", err)
				}
				res, err := p.Reserve(e, Resources{})
				if err != nil || res.slot != ordinary.next || res.Return() != nil {
					t.Fatalf("next ordinary head was unavailable: %v", err)
				}
			}
		})
	}
}

func TestReturnedReceiptHidesQueueSuccessor(t *testing.T) {
	type observation struct {
		returned                           frameRecord
		recordFree, ordinaryFree, ctrlFree int
		pins                               int
		used, control                      Resources
	}
	var previous observation
	var previousClaims []policyClaim
	for _, sendSecond := range []bool{false, true} {
		var loans [2]InputLoan
		f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Records: 2, OnChunk: func(_ Endpoint, chunk InputChunk) {
			for i := range loans {
				var err error
				if loans[i], err = chunk.Retain(); err != nil {
					t.Fatal(err)
				}
			}
		}})
		feedAssembly(t, f, e, []byte{1, 'x'}, 2)
		first := queueNativeByte(t, f, e)
		draft, err := f.Borrow(e, 1)
		if err != nil {
			t.Fatal(err)
		}
		second, err := draft.Commit(1)
		if err != nil {
			t.Fatal(err)
		}
		if sendSecond {
			if _, err := f.TrySend(e, second); err != nil {
				t.Fatal(err)
			}
		}
		c := &f.conns[e.slot]
		var notified []int
		f.options.OnReceipt = func(r Receipt) {
			notified = append(notified, r.accepted.slot)
			if err := r.Return(); err != nil {
				t.Fatal(err)
			}
			if r != first {
				return
			}
			seen := observation{c.records[r.accepted.slot], c.record, p.state.ordinaryFree, p.state.controlFree,
				c.loans, p.state.used, p.state.controlUsed}
			claims := slices.Clone(p.state.claims)
			for i := range claims {
				if claims[i].live && claims[i].endpoint != e {
					t.Fatal("live claim refers to another endpoint")
				}
				claims[i].endpoint.owner = nil // compare the two owner-local heaps up to owner identity
			}
			if sendSecond && (seen != previous || !slices.Equal(claims, previousClaims)) {
				t.Fatal("the returned record or allocator distinguished the two send queues")
			}
			previous, previousClaims = seen, claims
		}
		p.state.stop(e)
		f.stop(c)
		want := []int{first.accepted.slot}
		if sendSecond {
			want = append(want, second.sealed.slot)
		} else if err := second.Return(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(notified, want) || previous.pins != 2 || previous.returned.next != -1 {
			t.Fatalf("notifications %v, want %v, pins %d, returned link %d", notified, want, previous.pins, previous.returned.next)
		}
		f.settled(c)
		p.state.settle(e)
		for _, l := range loans {
			if err := l.Return(); err != nil {
				t.Fatal(err)
			}
		}
		if p.Stats().Residents != 0 || p.Stats().Used != (Resources{}) {
			t.Fatal("surviving loans failed to settle the endpoint")
		}
	}
}

func receiptOwnerCut(t *testing.T) (*Framed, *Policy[int], Endpoint, Message) {
	t.Helper()
	f, p, e := nativeStateOptions(t, FramedOptions{Residents: 1, Blocks: 4, Records: 4, InputBlocks: 4, MaxMessage: 9000, Messages: 1})
	inbox, err := f.Inbox(e)
	if err != nil {
		t.Fatal(err)
	}
	feedAssembly(t, f, e, frameBytes(nil), 1)
	m, err := inbox.Take()
	if err != nil {
		t.Fatal(err)
	}
	return f, p, e, m
}

func TestReceiptReturnsItsBookedReservation(t *testing.T) {
	f, p, e, m := receiptOwnerCut(t)
	msg := p.state.claims[f.conns[e.slot].messages[m.messageSlot].charge.slot].amount
	if msg != (Resources{Records: 1, Spans: 3, Waiters: 1}) {
		t.Fatalf("held message charge = %+v", msg)
	}
	base, control := p.state.used.sub(msg), p.state.controlUsed
	baseClaims := p.state.slots[e.slot].claims - 1
	other, err := f.Borrow(e, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, otherRecord := other.lookup(frameDraft)
	otherTicket := otherRecord.charge
	otherAmount := Resources{Bytes: framer.MaxHeaderSize, Records: 1, Spans: 1, Receipts: 1}
	d, err := f.Borrow(e, 9000)
	if err != nil {
		t.Fatal(err)
	}
	c, r := d.lookup(frameDraft)
	if err := m.Return(); err != nil {
		t.Fatal(err)
	}
	ticket := r.charge
	amount := Resources{Bytes: 16384 + framer.MaxHeaderSize, Blocks: 2, Records: 1, Spans: 3, Receipts: 1}
	checkBooked := func() {
		t.Helper()
		claim := p.state.claims[ticket.slot]
		if ticket.ledger != &p.state || r.charge != ticket || ticket.slot == otherTicket.slot ||
			!claim.live || claim.control || claim.endpoint != e ||
			claim.generation != ticket.generation || claim.amount != amount ||
			p.state.used != base.add(otherAmount).add(amount) || p.state.controlUsed != control ||
			p.state.slots[e.slot].claims != baseClaims+2 {
			t.Fatal("record, ticket and resource counters disagree")
		}
	}
	checkBooked()
	record, err := d.Commit(5)
	if err != nil {
		t.Fatal(err)
	}
	checkBooked()
	receipt, err := f.TrySend(e, record)
	if err != nil {
		t.Fatal(err)
	}
	if err := receipt.Return(); err != ErrWouldBlock {
		t.Fatalf("queued receipt returned %v", err)
	}
	checkBooked()
	r.host = true
	f.written(c, &uring.CQEView{Res: 1})
	checkBooked()
	r.host = true
	f.written(c, &uring.CQEView{Res: int32(r.headerLen + r.length - r.offset)})
	checkBooked()
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
	survivor := p.state.claims[otherTicket.slot]
	if r.charge.ledger != nil || p.state.claims[ticket.slot].live || !survivor.live ||
		survivor.generation != otherTicket.generation || survivor.amount != otherAmount ||
		p.state.used != base.add(otherAmount) || p.state.controlUsed != control || p.state.slots[e.slot].claims != baseClaims+1 {
		t.Fatal("return did not debit exactly the selected record")
	}
	reused, err := f.Borrow(e, 9000)
	if err != nil {
		t.Fatal(err)
	}
	_, current := reused.lookup(frameDraft)
	if reused.slot != d.slot || reused.generation == d.generation ||
		current.charge.slot != ticket.slot || current.charge.generation == ticket.generation {
		t.Fatal("fixture did not reuse both slots with fresh generations")
	}
	if receipt.Return() != ErrClosed || ticket.Return() != ErrClosed ||
		!p.state.claims[current.charge.slot].live || p.state.used != base.add(otherAmount).add(amount) {
		t.Fatal("a stale alias changed the new reservation")
	}
	if reused.Abort() != nil || other.Abort() != nil || p.state.used != base ||
		p.state.controlUsed != control || p.state.slots[e.slot].claims != baseClaims {
		t.Fatal("remaining reservations failed to reconcile")
	}
}

func newReceiptRuntime(t testing.TB, residents int) (*Runtime, *Framed, *Policy[int]) {
	t.Helper()
	f, err := NewFramed(FramedOptions{Residents: residents, Blocks: 1, Records: 1})
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultRuntimeOptions()
	opts.Framed = f
	rt, p := newReceiptOwner(t, residents, opts)
	return rt, f, p
}

func newReceiptOwner(t testing.TB, residents int, opts RuntimeOptions) (*Runtime, *Policy[int]) {
	t.Helper()
	p, err := NewPolicy(PolicyOptions[int]{
		Residents: residents, Inbound: residents, Outbound: residents,
		Reservations: 6 * residents, ControlReservations: 2 * residents,
		Budget: Resources{Bytes: 1 << 18, Blocks: 4 * residents, Records: 2 * residents,
			Spans: 4 * residents, Requests: 4 * residents, Receipts: 2 * residents, Waiters: 2},
		ControlReserve: Resources{Requests: 2 * residents, Waiters: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	opts.Policy = p
	opts.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18
	}}
	rt, err := NewRuntime(NoopHandler{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return rt, p
}

func acceptReceiptPeer(t *testing.T, rt *Runtime) Endpoint {
	t.Helper()
	e, _ := acceptReceiptSocket(t, rt)
	return e
}

func acceptReceiptSocket(t testing.TB, rt *Runtime) (Endpoint, *sock.NetSocket) {
	t.Helper()
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pair[1].Close() })
	fd := pair[0].FD().Raw()
	rt.onAccept(context.Background(), &uring.CQEView{Res: fd, Flags: uring.IORING_CQE_F_MORE}, -1)
	e, ok := rt.Endpoint(Conn(fd))
	if !ok {
		t.Fatal("accepted connection has no policy endpoint")
	}
	return e, pair[1]
}

func TestPostedReceiptSharesPolicyLedger(t *testing.T) {
	for _, class := range []string{"ordinary", "control"} {
		t.Run(class, func(t *testing.T) {
			rt, f, p := newReceiptRuntime(t, 2)
			var receipt Receipt
			var survivor Reservation
			t.Cleanup(func() {
				f.options.OnReceipt = nil
				_ = survivor.Return()
				_ = receipt.Return()
			})
			a, b := acceptReceiptPeer(t, rt), acceptReceiptPeer(t, rt)
			var err error
			receipt = queueNativeByte(t, f, a)
			r := &f.conns[a.slot].records[receipt.accepted.slot]
			pollNativeUntil(t, rt, func() bool { return r.host })
			paid := r.charge
			s := &p.state
			charge := s.claims[paid.slot]
			reserve, free := p.Reserve, &s.ordinaryFree
			if class == "control" {
				reserve, free = p.ReserveControl, &s.controlFree
			}
			notices := 0
			f.options.OnReceipt = func(got Receipt) {
				state, alive := got.Observe()
				if got != receipt || !alive || !state.Done || state.Err != ErrClosed {
					t.Fatalf("stop notification = %+v, live %t", state, alive)
				}
				notices++
				if state.Released {
					return
				}
				if !r.host || got.Return() != ErrWouldBlock {
					t.Fatal("posted receipt lost its host loan")
				}
				i := *free
				if i < 0 || s.claims[i].live || s.claims[i].next < 0 {
					t.Fatal("expected two free claim cells")
				}
				// Start two grants from exhaustion on this otherwise idle cell.
				s.claims[i].generation = ^uint64(0) - 2
				next := s.claims[i].next
				before, count := p.Stats().Used, s.slots[b.slot].claims
				var copyOfFirst Reservation
				for n := 0; n < 2; n++ {
					ticket, err := reserve(b, Resources{Waiters: 1})
					if err != nil || ticket.slot != i || ticket.generation != ^uint64(0)-1+uint64(n) {
						t.Fatalf("grant %d = %+v, %v", n+1, ticket, err)
					}
					if n == 0 {
						copyOfFirst = ticket
					} else if copyOfFirst.Return() != ErrClosed {
						t.Fatal("a copied ticket spent the next generation")
					}
					if _, err := reserve(b, Resources{Waiters: 1}); err != ErrWouldBlock || *free != next {
						t.Fatalf("quota pressure changed the next free cell: %v", err)
					}
					if err := ticket.Return(); err != nil || *free != i || p.Stats().Used != before || s.slots[b.slot].claims != count {
						t.Fatalf("repaid grant %d changed occupancy: %v", n+1, err)
					}
				}
				if _, err := reserve(b, Resources{}); err != ErrWouldBlock || *free != next || s.claims[i].generation != 0 {
					t.Fatalf("exhausted head admitted an empty request or retained its slot: %v", err)
				}
				survivor, err = reserve(b, Resources{Waiters: 1})
				if err != nil || survivor.slot != next || r.charge != paid || s.claims[paid.slot] != charge {
					t.Fatalf("successor booking disturbed the pending receipt: %v", err)
				}
			}
			if err := f.Abort(a); err != nil {
				t.Fatal(err)
			}
			pollNativeUntil(t, rt, func() bool { state, _ := receipt.Observe(); return state.Released })
			if notices != 2 || receipt.Return() != nil || receipt.Return() != ErrClosed {
				t.Fatalf("receipt did not settle exactly once after %d notifications", notices)
			}
			if survivor.Return() != nil || survivor.Return() != ErrClosed {
				t.Fatal("settlement spent the other resident's reservation")
			}
		})
	}
}

func TestPostedReceiptAdmissionAtCallbackReturn(t *testing.T) {
	for _, tc := range []struct {
		name           string
		residents      int
		lastGeneration bool
	}{
		{"last-slot", 2, false}, {"spare", 3, false}, {"exhausted-with-spare", 3, true},
	} {
		for _, timing := range []string{"inside", "after"} {
			t.Run(tc.name+"/"+timing, func(t *testing.T) {
				rt, f, p := newReceiptRuntime(t, tc.residents)
				a := acceptReceiptPeer(t, rt)
				if tc.lastGeneration {
					p.state.slots[p.state.free].generation = ^uint64(0) - 1
				}
				b := acceptReceiptPeer(t, rt)
				spare := p.state.free
				local, ok := p.Local(b)
				if !ok {
					t.Fatal("missing sibling state")
				}
				*local = 1
				finalized := 0
				p.options.Finalize = func(state *int) { finalized += *state }
				pin, err := p.ReserveControl(b, Resources{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = pin.Return() })
				if err := f.Abort(b); err != nil {
					t.Fatal(err)
				}
				pollNativeUntil(t, rt, func() bool {
					s := &p.state.slots[b.slot]
					return s.life.settled() && s.claims == 1
				})

				listener, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
				address := listener.Addr().String()
				var conn Conn
				connect := func(want int) {
					t.Helper()
					got, err := rt.Connect("tcp4", address)
					if want < 0 {
						if err != ErrWouldBlock {
							t.Fatalf("Connect with unavailable head = %v", err)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					endpoint, ok := rt.Endpoint(got)
					if !ok || endpoint.slot != want || endpoint == a || endpoint == b {
						t.Fatalf("replacement = %+v, want fresh endpoint at slot %d", endpoint, want)
					}
					conn = got
				}

				receipt := queueNativeByte(t, f, a)
				record := &f.conns[a.slot].records[receipt.accepted.slot]
				t.Cleanup(func() {
					f.options.OnReceipt = nil
					_ = receipt.Return()
				})
				pollNativeUntil(t, rt, func() bool { return record.host })
				paid := record.charge
				f.options.OnReceipt = func(got Receipt) {
					state, live := got.Observe()
					if got != receipt || !live || !state.Done {
						t.Fatalf("unexpected receipt notification %+v", state)
					}
					if state.Released {
						return
					}
					if got.Return() != ErrWouldBlock || pin.Return() != nil || pin.Return() != ErrClosed {
						t.Fatal("pending receipt and sibling ticket have the wrong return outcomes")
					}
					if finalized != 0 || !p.state.slots[b.slot].queued || p.state.free != spare {
						t.Fatal("returning the last ticket exposed the sibling during dispatch")
					}
					if timing == "inside" {
						connect(spare)
					}
				}
				if err := f.Abort(a); err != nil {
					t.Fatal(err)
				}
				if finalized != 1 || p.state.free != b.slot || !record.host ||
					record.charge != paid || !p.state.claims[paid.slot].live || receipt.Return() != ErrWouldBlock {
					t.Fatal("callback return lost the pending SEND or failed to release its sibling")
				}
				if timing == "after" && tc.lastGeneration {
					connect(-1)
					if p.state.free != spare || p.state.slots[b.slot].generation != 0 {
						t.Fatal("exhausted resident still precedes the spare")
					}
					connect(spare)
				} else if timing == "after" || spare < 0 {
					connect(b.slot)
				}
				pollNativeUntil(t, rt, func() bool {
					_, pending := rt.pendingConns[conn]
					state, _ := receipt.Observe()
					return !pending && state.Released
				})
				if _, ok := rt.Endpoint(conn); !ok || receipt.Return() != nil || finalized != 1 {
					t.Fatal("readmitted connection or original receipt failed to settle")
				}
			})
		}
	}
}

func TestPostedSendAcrossFramedPreparation(t *testing.T) {
	for _, cut := range []string{"ordinary-budget", "control-budget", "prepared"} {
		t.Run(cut, func(t *testing.T) {
			rt, f, p := newReceiptRuntime(t, 3)
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			address := listener.Addr().String()
			conn, err := rt.Connect("tcp4", address)
			if err != nil {
				t.Fatal(err)
			}
			pollNativeUntil(t, rt, func() bool { _, pending := rt.pendingConns[conn]; return !pending })
			a, ok := rt.Endpoint(conn)
			if !ok {
				t.Fatal("outbound endpoint failed to open")
			}
			if err := listener.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			peer, err := listener.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = peer.Close() })
			b := acceptReceiptPeer(t, rt)

			send := queueNativeByte(t, f, a)
			record := &f.conns[a.slot].records[send.accepted.slot]
			pollNativeUntil(t, rt, func() bool { return record.host && record.offset == record.headerLen })
			posted, claim := *record, p.state.claims[record.charge.slot]
			var token takt.Token
			rt.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
				if route.kind == runtimeRouteSend && route.fd == int32(conn) {
					token = tok
				}
				return true
			})
			if token == 0 {
				t.Fatal("payload SEND has no route")
			}
			sibling := queueNativeByte(t, f, b)
			t.Cleanup(func() {
				f.options.OnReceipt = nil
				_ = send.Return()
				_ = sibling.Return()
			})
			if cut != "prepared" {
				reserve := p.Reserve
				if cut == "control-budget" {
					reserve = p.ReserveControl
				}
				// Either class has two spare request units. Leave only one.
				pressure, err := reserve(a, Resources{Requests: 1})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = pressure.Return() })
			}
			candidate := p.state.free
			head := p.state.ordinaryFree
			// Place an idle ordinary ticket one successful issue from exhaustion.
			p.state.claims[head].generation = ^uint64(0) - 1
			called := false
			f.options.OnReceipt = func(got Receipt) {
				if got != sibling {
					t.Fatal("unexpected callback during sibling retirement")
				}
				called = true
				before := p.Stats()
				next, err := rt.Connect("tcp4", address)
				if cut == "prepared" {
					e, live := rt.Endpoint(next)
					c := &f.conns[candidate]
					if err != nil || !live || e.slot != candidate || e != c.endpoint ||
						c.inputCharge.slot != head || c.inputCharge.generation != ^uint64(0) ||
						p.state.slots[candidate].claims != 2 || !p.state.claims[c.controlCharge.slot].control {
						t.Fatalf("replacement preparation = %+v, %v", e, err)
					}
				} else {
					after := p.Stats()
					if err != ErrWouldBlock || after.Used != before.Used || after.Outbound != before.Outbound ||
						after.Residents != before.Residents+1 || !p.state.slots[candidate].queued ||
						p.state.slots[candidate].claims != 0 || f.conns[candidate].endpoint.owner != nil {
						t.Fatalf("replacement refusal = %v, occupancy before %+v after %+v", err, before, after)
					}
					probe, err := p.Reserve(a, Resources{})
					if cut == "control-budget" {
						if err != ErrWouldBlock || p.state.ordinaryFree == head {
							t.Fatalf("ordinary probe after refunded input = %v", err)
						}
					} else if err != nil || probe.slot != head || probe.generation != ^uint64(0) || probe.Return() != nil {
						t.Fatalf("ordinary probe after immediate refusal = %+v, %v", probe, err)
					}
				}
				route, live := rt.routes.Load(token)
				if !live || route.kind != runtimeRouteSend || route.fd != int32(conn) || *record != posted ||
					p.state.claims[posted.charge.slot] != claim || send.Return() != ErrWouldBlock {
					t.Fatal("replacement preparation disturbed the original payload SEND")
				}
			}
			if err := f.Abort(b); err != nil || !called {
				t.Fatalf("sibling retirement = %v, callback ran %t", err, called)
			}
			f.options.OnReceipt = nil
			if cut != "prepared" && p.state.free != candidate {
				t.Fatal("outer return did not release the refused resident")
			}
			pollNativeUntil(t, rt, func() bool { state, _ := send.Observe(); return state.Released })
			if state, live := send.Observe(); !live || !state.Done || state.Err != nil || state.Written != 1 {
				t.Fatalf("payload receipt = %+v, live %t", state, live)
			}
			if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var wire [2]byte
			if _, err := io.ReadFull(peer, wire[:]); err != nil || wire != [2]byte{1, 'x'} {
				t.Fatalf("peer received %x, %v", wire, err)
			}
			if send.Return() != nil || send.Return() != ErrClosed || sibling.Return() != nil {
				t.Fatal("original receipts failed to retire independently")
			}
		})
	}
}

func TestStoppedReceiptRetiresWithSibling(t *testing.T) {
	for _, order := range []string{"target-first", "cancel-first"} {
		t.Run(order, func(t *testing.T) {
			f, p, e, m := receiptOwnerCut(t)
			c, rt := &f.conns[e.slot], f.runtime
			const conn Conn = 7
			sibling, err := f.Borrow(e, 0)
			if err != nil {
				t.Fatal(err)
			}
			d, err := f.Borrow(e, 9000)
			if err != nil {
				t.Fatal(err)
			}
			record, err := d.Commit(5)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := f.TrySend(e, record)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Return(); err != nil {
				t.Fatal(err)
			}
			rt.routes = newBoundedTokenRouteTable[runtimeCompletionRoute](4)
			rt.closing = make(map[Conn]struct{})
			const header, target, control = takt.Token(7), takt.Token(8), takt.Token(9)
			rt.rememberRoute(header, runtimeRouteSend, int32(conn))
			c.records[c.head].host = true
			ctx := context.Background()
			rt.handleExtCQE(ctx, tokenExtCQE(header, 1, 0))
			rt.rememberRoute(target, runtimeRouteSend, int32(conn))
			c.records[c.head].host = true
			if err := f.reserveMessage(c); err != nil {
				t.Fatal(err)
			}
			rt.cancelStarter = func(takt.Token) (takt.Token, error) { return control, nil }
			closed := 0
			rt.closeStarter = func(conn Conn) error {
				closed++
				delete(rt.closing, conn)
				f.settled(c)
				p.state.settle(e)
				return nil
			}
			if !rt.beginClose(conn) {
				t.Fatal("close did not start")
			}
			if _, err := rt.progressConnClose(ctx, conn); err != nil {
				t.Fatal(err)
			}
			if rt.routes.Len() != 2 || receipt.Return() != ErrWouldBlock {
				t.Fatal("missing target or cancel")
			}
			first, second := tokenExtCQE(target, 2, 0), tokenExtCQE(control, 0, 0)
			if order == "cancel-first" {
				first, second = second, first
			}
			rt.handleExtCQE(ctx, first)
			if _, err := rt.progressConnClose(ctx, conn); err != nil || closed != 0 {
				t.Fatal("premature close", err)
			}
			rt.handleExtCQE(ctx, second)
			if _, err := rt.progressConnClose(ctx, conn); err != nil {
				t.Fatal(err)
			}
			got, ok := receipt.Observe()
			if closed != 1 || !ok || !got.Done || !got.Released || got.Written != 2 || got.Err != ErrClosed {
				t.Fatalf("closes=%d, receipt=%+v, present=%t", closed, got, ok)
			}
			if err := receipt.Return(); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Borrow(e, 0); err != ErrClosed {
				t.Fatalf("settled borrow=%v", err)
			}
			if receipt.Return() != ErrClosed || p.state.slots[e.slot].claims != 1 {
				t.Fatal("only sibling should remain")
			}
			if err := sibling.Abort(); err != nil || p.Stats().Residents != 0 {
				t.Fatal("sibling release did not retire the endpoint", err)
			}
		})
	}
}

func TestReceiptFinalizerSeesReleasedLedger(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		f, p, e := nativeState(t)
		d, err := f.Borrow(e, 8)
		if err != nil {
			t.Fatal(err)
		}
		c, r := d.lookup(frameDraft)
		ticket := r.charge
		record, err := d.Commit(8)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := f.TrySend(e, record)
		if err != nil {
			t.Fatal(err)
		}
		finalized := 0
		p.options.Finalize = func(*int) {
			finalized++
			if p.state.claims[ticket.slot].live || r.phase != 0 || r.charge.ledger != nil ||
				p.state.slots[e.slot].claims != 0 || p.state.used != (Resources{}) || p.state.controlUsed != (Resources{}) {
				t.Error("finalizer observed outstanding claims or a live receipt")
			}
		}
		r.host = true
		p.state.stop(e)
		f.stop(c)
		if receipt.Return() != ErrWouldBlock || !p.state.claims[ticket.slot].live {
			t.Fatal("stop debited a pending host target")
		}
		f.written(c, &uring.CQEView{Res: 1})
		f.settled(c)
		p.state.settle(e)
		if p.state.slots[e.slot].claims != 1 || finalized != 0 {
			t.Fatal("a settled endpoint lost its receipt reservation")
		}
		f.runtime.dispatchActive = deferred
		if err := receipt.Return(); err != nil {
			t.Fatal(err)
		}
		if deferred {
			if finalized != 0 || !p.state.slots[e.slot].queued {
				t.Fatal("finalization escaped the enclosing dispatch")
			}
			f.runtime.dispatchActive = false
			p.state.finish()
		}
		if finalized != 1 || receipt.Return() != ErrClosed || ticket.Return() != ErrClosed || p.Stats().Residents != 0 {
			t.Fatal("finalization or a repeated return changed the settled ledger")
		}
	}
}

func TestOutputEndPreservesReceiptAndInput(t *testing.T) {
	f, p, e, m := receiptOwnerCut(t)
	receipt := queueNativeByte(t, f, e)
	c := &f.conns[e.slot]
	before, claims := p.Stats(), p.state.slots[e.slot].claims
	if err := f.End(e, Output); err != nil {
		t.Fatal(err)
	}
	// Revocation precedes size validation for both an ended and a missing endpoint.
	for _, endpoint := range []Endpoint{e, {}} {
		if _, err := f.Borrow(endpoint, -1); err != ErrClosed {
			t.Fatalf("borrow after revocation = %v", err)
		}
	}
	if p.Stats() != before || p.state.slots[e.slot].claims != claims || receipt.Return() != ErrWouldBlock {
		t.Fatal("ending output changed a pending receipt or its reservation")
	}
	if err := m.Return(); err != nil {
		t.Fatal(err)
	}
	feedAssembly(t, f, e, frameBytes([]byte{'x'}), 2)
	q, _ := f.Inbox(e)
	next, err := q.Take()
	if err != nil {
		t.Fatal(err)
	}
	messageMatches(t, next, []byte{'x'})
	if err := next.Return(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // one header byte and one payload byte
		c.records[c.head].host = true
		f.written(c, &uring.CQEView{Res: 1})
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
}
