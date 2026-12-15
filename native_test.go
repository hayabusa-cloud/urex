// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex"
)

func TestNativeHandleKinds(t *testing.T) {
	handles := []reflect.Type{
		reflect.TypeFor[urex.Endpoint](), reflect.TypeFor[urex.Reservation](),
		reflect.TypeFor[urex.Draft](), reflect.TypeFor[urex.Record](), reflect.TypeFor[urex.Receipt](),
		reflect.TypeFor[urex.Inbox](), reflect.TypeFor[urex.Message](),
		reflect.TypeFor[urex.InputChunk](), reflect.TypeFor[urex.StreamChunk](), reflect.TypeFor[urex.InputLoan](),
		reflect.TypeFor[urex.PacketDraft](), reflect.TypeFor[urex.Packet](), reflect.TypeFor[urex.PacketReceipt](),
		reflect.TypeFor[urex.PacketAttempt](), reflect.TypeFor[urex.PacketWait](),
		reflect.TypeFor[urex.PacketView](), reflect.TypeFor[urex.PacketLoan](),
	}
	// Check both directions. Different entries must also fail if one
	// handle becomes an alias of another.
	check := func(types []reflect.Type) {
		for i, from := range types {
			for j, to := range types {
				if i != j && from.ConvertibleTo(to) {
					t.Errorf("%v must not be convertible to %v", from, to)
				}
			}
		}
	}
	check(handles)
	for i, handle := range handles {
		handles[i] = reflect.PointerTo(handle)
	}
	check(handles)
}

func nativeFixture(t testing.TB, o urex.FramedOptions, h urex.Handler) (*urex.Runtime, *urex.Framed, *urex.Policy[int]) {
	return nativePolicyFixture(t, o, h, nil)
}

func TestNativeStopReceiptOrder(t *testing.T) {
	for _, profile := range []struct {
		name string
		size [3]int
	}{
		{"all-empty", [3]int{}},
		{"empty-head", [3]int{0, 1, 1}},
		{"empty-suffix", [3]int{8193, 0, 0}},
		{"both-have-blocks", [3]int{8193, 0, 1}},
	} {
		for _, posted := range []bool{false, true} {
			t.Run(profile.name+"/posted="+strconv.FormatBool(posted), func(t *testing.T) {
				checkStoppedQueue(t, profile.size, posted)
			})
		}
	}
}

func checkStoppedQueue(t *testing.T, size [3]int, posted bool) {
	t.Helper()
	var rt *urex.Runtime
	var endpoint urex.Endpoint
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) { endpoint, _ = rt.Endpoint(conn) })
	var warm, pending []urex.Receipt
	var notices, released []int
	var primed int
	opts := urex.FramedOptions{Residents: 1, Records: 3, Blocks: 4, MaxMessage: 9000}
	opts.OnReceipt = func(r urex.Receipt) {
		if pending == nil {
			if primed >= len(warm) || warm[primed] != r || r.Return() != nil {
				t.Fatal("initial FIFO completion or return failed")
			}
			primed++
			return
		}
		i := slices.Index(pending, r)
		state, ok := r.Observe()
		if i < 0 || !ok || !state.Done || state.Err != urex.ErrClosed {
			t.Fatalf("receipt %d at stop: present=%v result=%+v", i, ok, state)
		}
		notices = append(notices, i)
		if !state.Released {
			if i != 0 || r.Return() != urex.ErrWouldBlock {
				t.Fatal("a host-held receipt became returnable")
			}
			return
		}
		released = append(released, i)
		if err := r.Return(); err != nil {
			t.Fatal(err)
		}
	}
	var f *urex.Framed
	var p *urex.Policy[int]
	rt, f, p = nativeFixture(t, opts, h)
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return endpoint != (urex.Endpoint{}) })
	send := func(n int) urex.Receipt {
		t.Helper()
		r, err := f.TrySend(endpoint, nativeRecord(t, f, endpoint, make([]byte, n)))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// Complete both a non-last and a last head, then use their freed slots.
	warm = append(warm, send(1), send(1))
	pollLifetimeUntil(t, rt, func() bool { return primed == len(warm) })
	for _, n := range size {
		pending = append(pending, send(n))
	}
	blocks, reusable := urex.FramedQueueBlocksForTest(f, endpoint, pending)
	free := reusable()
	if posted {
		// Poll first dispatches ready CQEs, then submits the head's header.
		if err := rt.Poll(); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Abort(endpoint); err != nil {
		t.Fatal(err)
	}
	wantNotices := []int{0, 1, 2}
	wantRelease := []int{0, 1, 2}
	if posted {
		wantNotices = append(wantNotices, 0)
		wantRelease = []int{1, 2, 0}
	}
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Residents == 0 })
	if !slices.Equal(notices, wantNotices) || !slices.Equal(released, wantRelease) {
		t.Fatalf("notices %v, released %v; want %v, %v", notices, released, wantNotices, wantRelease)
	}
	for _, i := range wantRelease {
		free = append(free, blocks[i]...)
	}
	if got := reusable(); !slices.Equal(got, free) {
		t.Fatalf("reusable block IDs %v, want %v", got, free)
	}
}

func nativePolicyFixture(t testing.TB, o urex.FramedOptions, h urex.Handler, configure func(*urex.PolicyOptions[int])) (*urex.Runtime, *urex.Framed, *urex.Policy[int]) {
	t.Helper()
	if o.Residents == 0 {
		o.Residents = 4
	}
	if o.Blocks == 0 {
		o.Blocks = 4
	}
	if o.Records == 0 {
		o.Records = 4
	}
	f, err := urex.NewFramed(o)
	if err != nil {
		t.Fatal(err)
	}
	n, q := o.Residents, o.Records
	inputs := max(1, o.InputBlocks)
	if o.Messages > 0 {
		inputs = max(inputs, 3*o.Messages)
	}
	po := urex.PolicyOptions[int]{Residents: n, Inbound: n, Outbound: n,
		Reservations: n * (q + o.Messages + 12), ControlReservations: n,
		Budget:         urex.Resources{Bytes: n * (8192*(inputs+o.Blocks) + 8*q), Blocks: n * (inputs + o.Blocks), Records: n * (q + o.Messages), Spans: n * (q*3 + 3*o.Messages), Requests: 4 * n, Receipts: n * q, Waiters: n * (8 + o.Messages)},
		ControlReserve: urex.Resources{Requests: 2 * n}}
	if configure != nil {
		configure(&po)
	}
	rt, p := startFramedTestRuntime(t, h, f, po)
	return rt, f, p
}

func TestNativeReserveDeadlineReturns(t *testing.T) {
	var rt *urex.Runtime
	var p *urex.Policy[int]
	var e urex.Endpoint
	var loans [2]urex.InputLoan
	var receipts [2]urex.Receipt
	var draft urex.Draft
	var sealed urex.Record
	var order []urex.Receipt
	var retained, reported bool
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	h.OnError(func(_ context.Context, err error) {
		if err != urex.ErrDeadline || reported {
			t.Errorf("unexpected error callback: %v", err)
			return
		}
		reported = true
		if before := p.Stats().Used.Waiters; before != 2 {
			t.Errorf("waiters before error handler return = %d", before)
		}
		if err := loans[0].Return(); err != nil {
			t.Errorf("return first loan: %v", err)
		}
	})
	opts := urex.FramedOptions{Residents: 1, Blocks: 5, Records: 4, OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
		for i := range loans {
			var err error
			if loans[i], err = c.Retain(); err != nil {
				t.Errorf("retain loan %d: %v", i, err)
			}
		}
		retained = true
	}, OnReceipt: func(r urex.Receipt) {
		if !reported || p.Stats().Used.Waiters != 1 || string(loans[1].Data()) != "x" {
			t.Error("receipt callback lost the earlier return or its live sibling")
		}
		if r == receipts[0] && receipts[1].Return() != urex.ErrWouldBlock {
			t.Error("later queued receipt became refundable before publication")
		}
		state, ok := r.Observe()
		if !ok || !state.Done || !state.Released || state.Err != urex.ErrClosed {
			t.Errorf("receipt at publication = %+v, present %t", state, ok)
		}
		before := p.Stats().ReleasedBlocks
		if r == receipts[0] {
			if err := draft.Abort(); err != nil || p.Stats().ReleasedBlocks-before != 2 {
				t.Errorf("return two draft blocks during first notification: %v", err)
			}
		} else if r == receipts[1] {
			if err := sealed.Return(); err != nil || p.Stats().ReleasedBlocks-before != 1 {
				t.Errorf("return sealed block during second notification: %v", err)
			}
		}
		order = append(order, r)
		released := p.Stats().ReleasedBlocks
		if err := r.Return(); err != nil {
			t.Errorf("return published receipt: %v", err)
		}
		if p.Stats().ReleasedBlocks != released {
			t.Error("returning a ready receipt released blocks twice")
		}
	}}
	var f *urex.Framed
	rt, f, p = nativePolicyFixture(t, opts, h, func(po *urex.PolicyOptions[int]) { po.Observations = 32 })
	peer := lifetimeClient(t, rt)
	if _, err := peer.Write([]byte{1, 'x'}); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return retained })
	var err error
	draft, err = f.Borrow(e, 8193)
	if err != nil {
		t.Fatal(err)
	}
	sealed = nativeRecord(t, f, e, []byte{'s'})
	for i := range receipts {
		var err error
		if receipts[i], err = f.TrySend(e, nativeRecord(t, f, e, []byte{'y'})); err != nil {
			t.Fatal(err)
		}
	}
	// No Poll between admission and expiry. Both records are still in the send queue.
	if err := p.Deadline(e, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	ticket, err := p.Reserve(e, urex.Resources{Waiters: 3})
	if err != urex.ErrDeadline || ticket != (urex.Reservation{}) || !reported {
		t.Fatalf("expired reserve returned ticket %v, error %v, reported %t", ticket != (urex.Reservation{}), err, reported)
	}
	if len(order) != 2 || order[0] != receipts[0] || order[1] != receipts[1] {
		t.Fatalf("receipt notifications out of queue order (%d received)", len(order))
	}
	if used := p.Stats().Used; used.Waiters != 1 || used.Receipts != 0 || used.Records != 0 {
		t.Fatalf("after expiry, usage = %+v", used)
	}
	if receipts[0].Return() != urex.ErrClosed || receipts[1].Return() != urex.ErrClosed ||
		loans[0].Return() != urex.ErrClosed || string(loans[1].Data()) != "x" {
		t.Fatal("an alias stayed live or a sibling lost its backing")
	}
	if err := loans[1].Return(); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().Residents == 0 })
	if p.Stats().Used != (urex.Resources{}) {
		t.Fatalf("retired endpoint left usage %+v", p.Stats().Used)
	}
}

func TestNativeChunkLoanReturnPairs(t *testing.T) {
	for _, first := range []int{3, 5, 9} {
		t.Run(strconv.Itoa(first), func(t *testing.T) {
			var loans [4]urex.InputLoan
			var returned [4]bool
			frames := 0
			finish := func(id int) {
				if !returned[id] {
					if err := loans[id].Return(); err != nil {
						t.Fatal(err)
					}
					returned[id] = true
				}
			}
			opts := urex.FramedOptions{Residents: 1, InputBlocks: 2, OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
				if !c.End {
					return
				}
				if frames < 2 {
					mask := first
					if frames == 1 {
						mask ^= 15
					}
					for id := range loans {
						if mask&(1<<id) != 0 {
							loan, err := c.Retain()
							if err != nil {
								t.Fatal(err)
							}
							loans[id] = loan
						}
					}
				} else if c.Length != 1 || len(c.Data) != 1 || c.Data[0] != 0x5a {
					t.Fatalf("unexpected probe chunk %+v", c)
				}
				frames++
			}}
			rt, _, policy := nativeFixture(t, opts, urex.NoopHandler{})
			peer := lifetimeClient(t, rt)
			var wire [8192]byte
			wire[0], wire[1], wire[2] = 0xfe, 0x1f, 0xfd
			for n := 1; n <= 2; n++ {
				if _, err := peer.Write(wire[:]); err != nil {
					t.Fatal(err)
				}
				pollLifetimeUntil(t, rt, func() bool { return frames == n })
			}
			if _, err := peer.Write([]byte{1, 0x5a}); err != nil {
				t.Fatal(err)
			}
			finish(0)
			finish(1)
			if s := policy.Stats(); s.Used.Waiters != 2 {
				t.Fatalf("two remaining waiters: %+v", s)
			}
			if first != 3 {
				for range 32 {
					if err := rt.Poll(); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
						t.Fatal(err)
					}
				}
				if frames != 2 {
					t.Fatal("probe reached a fully pinned arena")
				}
				for id := 2; id < 4; id++ {
					if first&(1<<id) != 0 {
						finish(id)
					}
				}
			}
			pollLifetimeUntil(t, rt, func() bool { return frames == 3 })
			for id := range loans {
				finish(id)
			}
		})
	}
}

func TestNativeCallbackShutdownCut(t *testing.T) {
	var rt *urex.Runtime
	var held, sibling urex.InputLoan
	var seen []byte
	o := urex.FramedOptions{Residents: 1, InputBlocks: 2, Quantum: 8, OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
		if len(c.Data) == 0 {
			return
		}
		seen = append(seen, c.Data...)
		if len(seen) != 1 {
			return
		}
		retain := func() urex.InputLoan {
			t.Helper()
			loan, err := c.Retain()
			if err != nil {
				t.Fatal(err)
			}
			return loan
		}
		old := retain()
		sibling = retain()
		if err := old.Return(); err != nil {
			t.Fatal(err)
		}
		held = retain()
		if err := old.Return(); !errors.Is(err, urex.ErrClosed) {
			t.Fatalf("old loan after reissue: %v", err)
		}
		if err := rt.Shutdown(); !errors.Is(err, urex.ErrWouldBlock) {
			t.Fatalf("shutdown in callback: %v", err)
		}
	}}
	var p *urex.Policy[int]
	rt, _, p = nativeFixture(t, o, urex.NoopHandler{})
	peer := lifetimeClient(t, rt)
	if _, err := peer.Write([]byte{1, 'a', 1, 'b', 1, 'c'}); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return len(seen) > 0 })
	if string(seen) != "a" {
		t.Errorf("ordinary delivery after callback shutdown: saw %q, want a", seen)
	}
	if p.Stats().Used.Waiters != 2 || string(held.Data()) != "a" || string(sibling.Data()) != "a" {
		t.Error("shutdown changed already-issued loans")
	}
	if err := held.Return(); err != nil {
		t.Fatal(err)
	}
	if p.Stats().Used.Waiters != 1 || string(sibling.Data()) != "a" {
		t.Error("return changed the sibling loan")
	}
	if err := sibling.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Residents != 0 || s.Used != (urex.Resources{}) {
		t.Fatalf("terminal accounting: %+v", s)
	}
}

func TestNativeFramedWireAndHalfClose(t *testing.T) {
	for _, outbound := range []bool{false, true} {
		t.Run(map[bool]string{false: "inbound", true: "outbound"}[outbound], func(t *testing.T) {
			var rt *urex.Runtime
			var f *urex.Framed
			var e urex.Endpoint
			h := new(urex.ServeMux)
			ready := func(c urex.Conn) { e, _ = rt.Endpoint(c) }
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { ready(c) })
			h.OnConnect(func(_ context.Context, c urex.Conn) { ready(c) })
			var input []byte
			messages, receipts, ends := 0, 0, 0
			o := urex.FramedOptions{OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
				input = append(input, c.Data...)
				if c.End {
					messages++
				}
			},
				OnReceipt: func(r urex.Receipt) {
					s, ok := r.Observe()
					if !ok || !s.Done || !s.Released || s.Err != nil {
						t.Errorf("receipt: %+v %v", s, ok)
					}
					receipts++
					if err := r.Return(); err != nil {
						t.Error(err)
					}
				},
				OnEnd: func(_ urex.Endpoint, _ urex.Direction) { ends++ }}
			rt, f, _ = nativeFixture(t, o, h)
			var peer net.Conn
			if outbound {
				ln := lifetimePeer(t)
				if _, err := rt.Connect("tcp4", ln.Addr().String()); err != nil {
					t.Fatal(err)
				}
				_ = rt.Poll()
				var err error
				peer, err = ln.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer peer.Close()
			} else {
				peer = lifetimeClient(t, rt)
			}
			pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
			large := bytes.Repeat([]byte{0x5a}, 16384)
			var wire []byte
			for _, data := range [][]byte{nil, []byte("abc"), large} {
				r := nativeRecord(t, f, e, data)
				if _, err := f.TrySend(e, r); err != nil {
					t.Fatal(err)
				}
				var header [8]byte
				n, _ := framer.EncodeHeader(header[:], uint64(len(data)), nil)
				wire = append(wire, header[:n]...)
				wire = append(wire, data...)
			}
			if err := f.End(e, urex.Output); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return receipts == 3 && ends == 1 })
			_ = peer.SetReadDeadline(time.Now().Add(time.Second))
			got, err := io.ReadAll(peer)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, wire) {
				t.Fatalf("wire mismatch: %d want %d", len(got), len(wire))
			}
			// Reverse direction remains usable after local output half-close.
			for _, b := range []byte{3, 'x', 'y', 'z', 0} {
				if _, err := peer.Write([]byte{b}); err != nil {
					t.Fatal(err)
				}
				for range 4 {
					_ = rt.Poll()
				}
			}
			if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return messages == 2 && ends == 2 })
			if string(input) != "xyz" {
				t.Fatalf("input %q", input)
			}
		})
	}
}

func TestNativeRetainedInputAndDraftAfterStop(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var conn urex.Conn
	var loan urex.InputLoan
	chunks := 0
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c; e, _ = rt.Endpoint(c) })
	o := urex.FramedOptions{Residents: 1, OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
		chunks++
		if chunks == 1 {
			var err error
			loan, err = c.Retain()
			if err != nil {
				t.Fatal(err)
			}
		}
	}}
	var f *urex.Framed
	var p *urex.Policy[int]
	rt, f, p = nativeFixture(t, o, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	if _, err := peer.Write([]byte{3, 'a', 'b', 'c'}); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return chunks == 1 })
	if _, err := peer.Write([]byte{3, 'd', 'e', 'f'}); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		_ = rt.Poll()
	}
	if chunks != 1 || string(loan.Data()) != "abc" {
		t.Fatal("retained input was overwritten or rearmed")
	}
	d, err := f.Borrow(e, 4)
	if err != nil {
		t.Fatal(err)
	}
	copy(d.Bytes(0), "held")
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		_ = rt.Poll()
	}
	if p.Stats().Residents != 1 || p.Stats().Inbound != 0 {
		t.Fatal("loan did not retain resident")
	}
	if err := rt.Shutdown(); !errors.Is(err, urex.ErrDrainTimeout) {
		t.Fatalf("shutdown: %v", err)
	}
	if string(loan.Data()) != "abc" || string(d.Bytes(0)) != "held" {
		t.Fatal("stop invalidated held storage")
	}
	if err := loan.Return(); err != nil {
		t.Fatal(err)
	}
	if err := loan.Return(); !errors.Is(err, urex.ErrClosed) {
		t.Fatal("duplicate loan credited")
	}
	if err := d.Abort(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if p.Stats().Residents != 0 || p.Stats().Used != (urex.Resources{}) {
		t.Fatal("resource charges leaked")
	}
}

func TestNativeOneByteChunkObservations(t *testing.T) {
	for _, tc := range []struct {
		name        string
		wire        byte
		chunks      int
		length      uint64
		begin, end  bool
		terminalErr error
	}{
		{"partial-header", 0xfe, 0, 0, false, false, io.ErrUnexpectedEOF},
		{"empty", 0, 1, 0, true, true, nil},
		{"begin-only", 2, 1, 2, true, false, io.ErrUnexpectedEOF},
		{"rejected-length", 3, 0, 0, false, false, framer.ErrTooLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var failure error
			var eof bool
			var chunks int
			h := new(urex.ServeMux)
			h.OnError(func(_ context.Context, err error) { failure = err })
			rt, _, _ := nativeFixture(t, urex.FramedOptions{
				Residents: 1, MaxMessage: 2,
				OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
					chunks++
					if c.Begin != tc.begin || c.End != tc.end || c.Length != tc.length || len(c.Data) != 0 || cap(c.Data) != 0 {
						t.Fatalf("unexpected chunk: begin=%t end=%t length=%d len=%d cap=%d", c.Begin, c.End, c.Length, len(c.Data), cap(c.Data))
					}
				},
				OnEnd: func(_ urex.Endpoint, direction urex.Direction) { eof = eof || direction == urex.Input },
			}, h)
			peer := lifetimeClient(t, rt)
			if n, err := peer.Write([]byte{tc.wire}); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return eof || failure != nil })
			if chunks != tc.chunks || !errors.Is(failure, tc.terminalErr) || eof != (tc.terminalErr == nil) {
				t.Fatalf("chunks=%d eof=%t err=%v", chunks, eof, failure)
			}
		})
	}
}

// All three targets receive one byte and later report the same truncation.
// The fourth peer supplies additional visits while the targets remain open.
func TestNativeIndependentChunkBoundaries(t *testing.T) {
	const targets, noiseFrames = 3, 64
	for mask := range 1 << targets {
		t.Run(strconv.Itoa(mask), func(t *testing.T) {
			var rt *urex.Runtime
			indices := map[urex.Endpoint]int{}
			var seen [targets + 1]int
			truncations := 0
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
				e, ok := rt.Endpoint(c)
				if !ok {
					t.Fatal("accepted connection has no endpoint")
				}
				indices[e] = len(indices)
			})
			h.OnError(func(_ context.Context, err error) {
				if !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("unexpected input error: %v", err)
				}
				truncations++
			})
			rt, _, _ = nativeFixture(t, urex.FramedOptions{
				Residents: targets + 1, MaxMessage: 2, Quantum: 1,
				OnChunk: func(e urex.Endpoint, c urex.InputChunk) {
					i, ok := indices[e]
					if !ok || !c.Begin || len(c.Data) != 0 || c.End != (i == targets) {
						t.Fatalf("unexpected boundary on endpoint %d: %+v", i, c.Chunk)
					}
					seen[i]++
				},
			}, h)
			addr := attachRuntimeListener(t, rt)
			var peers [targets + 1]*net.TCPConn
			for i := range peers {
				client, err := net.DialTimeout("tcp4", addr, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { client.Close() })
				peers[i] = client.(*net.TCPConn)
				pollLifetimeUntil(t, rt, func() bool { return len(indices) == i+1 })
			}
			for i := range targets {
				marker := byte(0xfe)
				if mask&(1<<i) != 0 {
					marker = 2
				}
				if n, err := peers[i].Write([]byte{marker}); n != 1 || err != nil {
					t.Fatal(n, err)
				}
			}
			if n, err := peers[targets].Write(make([]byte, noiseFrames)); n != noiseFrames || err != nil {
				t.Fatal(n, err)
			}
			pollLifetimeUntil(t, rt, func() bool { return seen[targets] == noiseFrames })
			for i := range targets {
				if err := peers[i].CloseWrite(); err != nil {
					t.Fatal(err)
				}
			}
			pollLifetimeUntil(t, rt, func() bool { return truncations == targets })
			for i := range targets {
				if seen[i] != (mask>>i)&1 {
					t.Fatalf("endpoint %d received %d begin callbacks for mask %03b", i, seen[i], mask)
				}
			}
		})
	}
}

func TestNativeQuantumValidationAndStop(t *testing.T) {
	for _, mode := range []string{"quantum", "first-stop", "oversize", "truncated-header", "truncated-body"} {
		t.Run(mode, func(t *testing.T) {
			var rt *urex.Runtime
			var conn urex.Conn
			events := 0
			var failure error
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c })
			h.OnError(func(_ context.Context, err error) { failure = err })
			o := urex.FramedOptions{Quantum: 1, MaxMessage: 4, OnChunk: func(_ urex.Endpoint, c urex.InputChunk) {
				events++
				if mode == "first-stop" {
					_ = rt.Close(conn)
				}
			}}
			rt, _, _ = nativeFixture(t, o, h)
			peer := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return conn != 0 })
			data := []byte{0, 0, 0}
			switch mode {
			case "oversize":
				data = []byte{5}
			case "truncated-header":
				data = []byte{0xfe, 0}
			case "truncated-body":
				data = []byte{4, 'a'}
			}
			if _, err := peer.Write(data); err != nil {
				t.Fatal(err)
			}
			if mode == "truncated-header" || mode == "truncated-body" {
				_ = peer.(*net.TCPConn).CloseWrite()
			}
			if mode == "quantum" || mode == "first-stop" {
				pollLifetimeUntil(t, rt, func() bool { return events > 0 })
				if events != 1 {
					t.Fatalf("quantum exceeded: %d", events)
				}
				if mode == "quantum" {
					pollLifetimeUntil(t, rt, func() bool { return events == 3 })
				} else {
					for range 20 {
						_ = rt.Poll()
					}
					if events != 1 {
						t.Fatal("delivered after stop")
					}
				}
			} else {
				pollLifetimeUntil(t, rt, func() bool { return failure != nil })
				want := io.ErrUnexpectedEOF
				if mode == "oversize" {
					want = framer.ErrTooLong
				}
				if !errors.Is(failure, want) {
					t.Fatalf("failure %v want %v", failure, want)
				}
			}
		})
	}
}

func TestNativeReleasePreservesSiblingDraft(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(conn) })
	rt, f, policy := nativePolicyFixture(t, urex.FramedOptions{Residents: 1, Blocks: 4, Records: 3}, h, func(p *urex.PolicyOptions[int]) {
		// The settled receipt keeps its ticket while the replacement takes its two blocks.
		p.Budget.Blocks += 2
		p.Budget.Bytes += 2 * 8192
		p.Observations = 64
	})
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	borrow := func() urex.Draft {
		t.Helper()
		d, err := f.Borrow(e, 8193)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Bytes(0)) != 8192 || len(d.Bytes(1)) != 1 {
			t.Fatal("expected both draft segments")
		}
		return d
	}
	first, sibling := borrow(), borrow()
	defer func() {
		if err := sibling.Abort(); err != nil {
			t.Error(err)
		}
	}()
	sibling.Bytes(0)[0], sibling.Bytes(1)[0] = 21, 22
	first.Bytes(0)[0] = 17
	record, err := first.Commit(1)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := f.TrySend(e, record)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := receipt.Return(); err != nil {
			t.Error(err)
		}
	}()
	booked := policy.Stats()
	var result urex.SendResult
	pollLifetimeUntil(t, rt, func() bool {
		var valid bool
		result, valid = receipt.Observe()
		return valid && result.Done
	})
	if !result.Released || result.Written != 1 || result.Err != nil {
		t.Fatalf("settled receipt = %+v", result)
	}
	if after := policy.Stats(); after.Used != booked.Used || after.ReleasedBlocks-booked.ReleasedBlocks != 2 {
		t.Fatalf("after one-byte commit: used %v -> %v, released %d blocks",
			booked.Used, after.Used, after.ReleasedBlocks-booked.ReleasedBlocks)
	}
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var wire [2]byte
	if _, err := io.ReadFull(peer, wire[:]); err != nil || wire != [2]byte{1, 17} {
		t.Fatalf("wire = %v, error = %v", wire, err)
	}
	replacement := borrow()
	replacement.Bytes(0)[0], replacement.Bytes(1)[0] = 31, 32
	if sibling.Bytes(0)[0] != 21 || sibling.Bytes(1)[0] != 22 {
		t.Error("writing the replacement changed a live sibling draft")
	}
	if err := replacement.Abort(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeShortCommitHeaderBoundary(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var written []int
	ended := false
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	rt, f, _ := nativeFixture(t, urex.FramedOptions{Residents: 1, Blocks: 4, Records: 2,
		OnReceipt: func(r urex.Receipt) {
			result, ok := r.Observe()
			if !ok || !result.Done || !result.Released || result.Err != nil {
				t.Errorf("receipt: %+v, valid %v", result, ok)
			}
			written = append(written, result.Written)
			if err := r.Return(); err != nil {
				t.Error(err)
			}
		},
		OnEnd: func(_ urex.Endpoint, d urex.Direction) { ended = ended || d == urex.Output },
	}, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	var wire []byte
	for _, frame := range []struct {
		length int
		header []byte
	}{{253, []byte{253}}, {254, []byte{254, 0, 254}}} {
		d, err := f.Borrow(e, 9000)
		if err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte{byte(frame.length)}, frame.length)
		copy(d.Bytes(0), data)
		r, err := d.Commit(frame.length)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.TrySend(e, r); err != nil {
			t.Fatal(err)
		}
		wire = append(wire, frame.header...)
		wire = append(wire, data...)
	}
	if err := f.End(e, urex.Output); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return len(written) == 2 && ended })
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(peer)
	if err != nil || !bytes.Equal(got, wire) || !slices.Equal(written, []int{253, 254}) {
		t.Fatalf("short commits: %d wire bytes, receipts %v, error %v", len(got), written, err)
	}
}

func TestNativePressureNoTransferAndEnd(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var conn urex.Conn
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c; e, _ = rt.Endpoint(c) })
	rt, f, p := nativeFixture(t, urex.FramedOptions{Residents: 1, Blocks: 1, Records: 1}, h)
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	r := nativeRecord(t, f, e, []byte("full"))
	if _, err := f.Borrow(e, 1); !errors.Is(err, urex.ErrWouldBlock) {
		t.Fatalf("pressure %v", err)
	}
	if _, err := f.TrySend(urex.Endpoint{}, r); !errors.Is(err, urex.ErrInvalidParam) {
		t.Fatal("foreign endpoint accepted")
	}
	if err := rt.Send(conn, []byte("raw")); !errors.Is(err, urex.ErrFramedOnly) {
		t.Fatal("codec bypass")
	}
	receipt, err := f.TrySend(e, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Return(); !errors.Is(err, urex.ErrClosed) {
		t.Fatal("accepted record remained caller-owned")
	}
	if err := receipt.Return(); !errors.Is(err, urex.ErrWouldBlock) {
		t.Fatal("released live receipt")
	}
	if err := f.End(e, urex.Output); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { s, _ := receipt.Observe(); return s.Done && s.Released })
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	for range 30 {
		_ = rt.Poll()
	}
	if p.Stats().Residents != 1 {
		t.Fatal("unreturned receipt did not retain resident")
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
	if err := receipt.Return(); !errors.Is(err, urex.ErrClosed) {
		t.Fatal("duplicate receipt credited")
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeStoppedSendCountsDeliveredPayload(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var conn urex.Conn
	closed := false
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c; e, _ = rt.Endpoint(c) })
	h.OnClose(func(_ context.Context, fd int32) { closed = fd == int32(conn) })
	rt, f, p := nativePolicyFixture(t, urex.FramedOptions{Residents: 1}, h, func(o *urex.PolicyOptions[int]) { o.Observations = 8 })
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	payload := bytes.Repeat([]byte{7}, 128)
	receipt, err := f.TrySend(e, nativeRecord(t, f, e, payload))
	if err != nil {
		t.Fatal(err)
	}
	defer receipt.Return()
	settled := p.Stats().TargetsSettled
	// Consuming the one-byte header completion submits the payload. Stop
	// polling here so its target completion cannot precede the close decision.
	pollLifetimeUntil(t, rt, func() bool { return p.Stats().TargetsSettled > settled })
	// Flush the published payload SQE without consuming its completion.
	if n, err := rt.Ring().WaitExtended(nil); err != nil || n != 0 {
		t.Fatalf("submit pending payload: %d %v", n, err)
	}
	if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var header [1]byte
	if _, err := io.ReadFull(peer, header[:]); err != nil || header[0] != byte(len(payload)) {
		t.Fatalf("header: %v %v", header, err)
	}
	var first [128]byte
	n, err := peer.Read(first[:])
	if err != nil || n == 0 {
		t.Fatalf("payload did not reach peer: %d %v", n, err)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	result, ok := receipt.Observe()
	if !ok || !result.Done || result.Released || result.Written != 0 || result.Err != urex.ErrClosed {
		t.Fatalf("close decision: %+v", result)
	}
	pollLifetimeUntil(t, rt, func() bool { return closed })
	tail, err := io.ReadAll(peer)
	if err != nil {
		t.Fatal(err)
	}
	delivered := n + len(tail)
	if delivered > len(payload) || !bytes.Equal(first[:n], payload[:n]) || !bytes.Equal(tail, payload[n:delivered]) {
		t.Fatal("wire payload changed")
	}
	result, ok = receipt.Observe()
	if !ok || !result.Done || !result.Released || result.Err != urex.ErrClosed || result.Written != delivered {
		t.Fatalf("settled receipt: %+v; peer received %d payload bytes", result, delivered)
	}
}

func TestNativeCancellationRetainsHostLoan(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var conn urex.Conn
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c; e, _ = rt.Endpoint(c) })
	rt, f, p := nativeFixture(t, urex.FramedOptions{Residents: 1}, h)
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	r := nativeRecord(t, f, e, bytes.Repeat([]byte{7}, 16000))
	receipt, err := f.TrySend(e, r)
	if err != nil {
		t.Fatal(err)
	}
	// The pump submits the first span after CQ dispatch. No later Poll has
	// observed that target's terminal completion when Close decides the result.
	if err := rt.Poll(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(conn); err != nil {
		t.Fatal(err)
	}
	s, ok := receipt.Observe()
	if !ok || !s.Done || s.Released || !errors.Is(s.Err, urex.ErrClosed) {
		t.Fatalf("early retirement: %+v %v", s, ok)
	}
	if err := receipt.Return(); !errors.Is(err, urex.ErrWouldBlock) {
		t.Fatalf("return live loan: %v", err)
	}
	if err := rt.Shutdown(); !errors.Is(err, urex.ErrDrainTimeout) {
		t.Fatalf("retained receipt: %v", err)
	}
	s, ok = receipt.Observe()
	if !ok || !s.Done || !s.Released {
		t.Fatalf("target not settled: %+v", s)
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if p.Stats().Used != (urex.Resources{}) {
		t.Fatal("cancellation leaked capacity")
	}
}
