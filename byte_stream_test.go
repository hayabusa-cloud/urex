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
	"slices"
	"strconv"
	"testing"
	"time"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func streamFixture(t *testing.T, o urex.ByteStreamOptions, h urex.Handler) (*urex.Runtime, *urex.ByteStream) {
	t.Helper()
	rt, stream, _ := streamPolicyFixture(t, o, h)
	return rt, stream
}

func streamPolicyFixture(t *testing.T, o urex.ByteStreamOptions, h urex.Handler) (*urex.Runtime, *urex.ByteStream, *urex.Policy[int]) {
	t.Helper()
	residents := max(1, o.Residents)
	o.Residents, o.Blocks, o.Records = residents, 8, 8
	s, err := urex.NewByteStream(o)
	if err != nil {
		t.Fatal(err)
	}
	p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: residents, Inbound: residents, Outbound: residents,
		Reservations: 32 * residents, ControlReservations: residents,
		Budget: urex.Resources{Bytes: 16 * 8192 * residents, Blocks: 16 * residents, Records: 8 * residents,
			Spans: 24 * residents, Requests: 4 * residents, Receipts: 8 * residents, Waiters: 8 * residents},
		ControlReserve: urex.Resources{Requests: 2 * residents}})
	if err != nil {
		t.Fatal(err)
	}
	opts := urex.DefaultRuntimeOptions()
	opts.Policy, opts.Stream = p, s
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	rt, err := urex.NewRuntime(h, opts)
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
	return rt, s, p
}

func TestByteStreamQuietReadCapacity(t *testing.T) {
	for _, capacity := range []int{2, 3, 4, 5} {
		t.Run(strconv.Itoa(capacity)+"-contexts", func(t *testing.T) {
			var peers [4]net.Conn
			var endpoints []urex.Endpoint
			rt, stream := streamFixture(t, urex.ByteStreamOptions{Residents: len(peers),
				OnOpen: func(e urex.Endpoint, _ urex.Admission) { endpoints = append(endpoints, e) },
			}, urex.NoopHandler{})
			addr := attachRuntimeListener(t, rt)
			ring := rt.Ring()
			var held []*uring.ExtSQE
			t.Cleanup(func() {
				for _, slot := range held {
					ring.PutExtSQE(slot)
				}
			})
			for i := range peers {
				if i == 2 {
					// The first two peers have pending reads. Make the last two
					// wait for their first read until the output is also queued.
					for slot := ring.ExtSQE(); slot != nil; slot = ring.ExtSQE() {
						held = append(held, slot)
					}
				}
				peer, err := net.DialTimeout("tcp4", addr, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				peers[i] = peer
				t.Cleanup(func() { _ = peer.Close() })
				pollLifetimeUntil(t, rt, func() bool { return len(endpoints) == i+1 })
			}

			queue := func(e urex.Endpoint, payload string) urex.Receipt {
				t.Helper()
				draft, err := stream.Borrow(e, len(payload))
				if err != nil {
					t.Fatal(err)
				}
				copy(draft.Bytes(0), payload)
				record, err := draft.Commit(len(payload))
				if err != nil {
					t.Fatal(err)
				}
				receipt, err := stream.TrySend(e, record)
				if err != nil {
					t.Fatal(err)
				}
				return receipt
			}
			first := queue(endpoints[0], "a")
			empty := queue(endpoints[0], "")
			tail := queue(endpoints[0], "b")
			other := queue(endpoints[1], "c")
			free := capacity - 2
			if len(held) < free {
				t.Fatalf("held %d ordinary contexts, need %d", len(held), free)
			}
			for _, slot := range held[:free] {
				ring.PutExtSQE(slot)
			}
			held = held[free:]

			poll := func() {
				t.Helper()
				if err := rt.Poll(); err != nil {
					t.Fatal(err)
				}
			}
			check := func(r urex.Receipt, want urex.SendResult) {
				t.Helper()
				if got, ok := r.Observe(); !ok || got != want {
					t.Fatalf("receipt = %+v, present=%t, want %+v", got, ok, want)
				}
			}
			one := urex.SendResult{Done: true, Released: true, Written: 1}
			poll()
			// The sweep resumes at the first waiting read. The reserve
			// serves one writer. A second needs an ordinary context left
			// after the quiet reads have taken their turns.
			firstBatch := 1
			if capacity > len(peers) {
				firstBatch++
			}
			waitForQueuedCQEs(t, ring, firstBatch)
			poll()
			check(first, one)
			check(empty, urex.SendResult{Done: true, Released: true})
			check(tail, urex.SendResult{})
			if firstBatch == 1 {
				// The second peer posted its SEND on the empty record's visit.
				check(other, urex.SendResult{})
				waitForQueuedCQEs(t, ring, 1)
			} else {
				check(other, one)
			}
			// Even if all four reads are now pending, the tail can post
			// without any peer writing or half-closing its input.
			poll()
			check(other, one)
			pollLifetimeUntil(t, rt, func() bool {
				result, _ := tail.Observe()
				return result.Released
			})
			check(tail, one)
			if capacity <= len(peers) {
				if spare := ring.ExtSQE(); spare != nil {
					ring.PutExtSQE(spare)
					t.Fatal("expected quiet reads to hold the entire ordinary pool")
				}
			}
			for _, r := range []urex.Receipt{first, empty, tail, other} {
				if err := r.Return(); err != nil {
					t.Fatal(err)
				}
			}
			for i, want := range []string{"ab", "c"} {
				if err := peers[i].SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				wire := make([]byte, len(want))
				if _, err := io.ReadFull(peers[i], wire); err != nil || string(wire) != want {
					t.Fatalf("peer %d read %q, err=%v, want %q", i, wire, err, want)
				}
			}
		})
	}
}

func TestEmptyReceiptShutdownCut(t *testing.T) {
	var rt *urex.Runtime
	var stream *urex.ByteStream
	var e urex.Endpoint
	var receipts, outputEnds int
	rt, stream = streamFixture(t, urex.ByteStreamOptions{
		OnOpen: func(endpoint urex.Endpoint, _ urex.Admission) { e = endpoint },
		OnReceipt: func(r urex.Receipt) {
			receipts++
			if err := r.Return(); err != nil {
				t.Fatal(err)
			}
			if err := rt.Shutdown(); !errors.Is(err, urex.ErrWouldBlock) {
				t.Fatalf("shutdown in receipt: %v", err)
			}
		},
		OnEnd: func(_ urex.Endpoint, d urex.Direction) {
			if d == urex.Output {
				outputEnds++
			}
		},
	}, urex.NoopHandler{})
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	draft, err := stream.Borrow(e, 0)
	if err != nil {
		t.Fatal(err)
	}
	record, err := draft.Commit(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.TrySend(e, record); err != nil {
		t.Fatal(err)
	}
	if err := stream.End(e, urex.Output); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return receipts == 1 })
	if outputEnds != 0 {
		t.Errorf("graceful output end after callback shutdown: %d", outputEnds)
	}
}

func TestByteStreamShutdownCreditsOnlyPostedRange(t *testing.T) {
	var rt *urex.Runtime
	var endpoint urex.Endpoint
	var receipt urex.Receipt
	var notices []urex.SendResult
	rt, stream := streamFixture(t, urex.ByteStreamOptions{
		OnOpen: func(e urex.Endpoint, _ urex.Admission) { endpoint = e },
		OnEnd: func(_ urex.Endpoint, direction urex.Direction) {
			if direction != urex.Input {
				return
			}
			if err := rt.Shutdown(); err != urex.ErrWouldBlock {
				t.Errorf("shutdown during input-end callback: %v", err)
			}
			if s, ok := receipt.Observe(); !ok || s != (urex.SendResult{}) {
				t.Errorf("receipt before callback returns: %+v, present=%v", s, ok)
			}
		},
		OnReceipt: func(r urex.Receipt) {
			s, ok := r.Observe()
			if r != receipt || !ok {
				t.Fatal("unexpected receipt")
			}
			notices = append(notices, s)
			err := r.Return()
			if s.Released && err != nil || !s.Released && err != urex.ErrWouldBlock {
				t.Errorf("return with Released=%v: %v", s.Released, err)
			}
		},
	}, urex.NoopHandler{})
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return endpoint != (urex.Endpoint{}) })
	prefix := bytes.Repeat([]byte{'a'}, 8192)
	draft, err := stream.Borrow(endpoint, len(prefix)+1)
	if err != nil {
		t.Fatal(err)
	}
	copy(draft.Bytes(0), prefix)
	draft.Bytes(1)[0] = 'b'
	record, err := draft.Commit(len(prefix) + 1)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err = stream.TrySend(endpoint, record); err != nil {
		t.Fatal(err)
	}
	if err := rt.Poll(); err != nil {
		t.Fatal(err)
	}
	// Flush the first SEND without reaping its completion. Seeing one byte
	// at the peer leaves the size of a possible short write to the kernel.
	if n, err := rt.Ring().WaitExtended(nil); err != nil || n != 0 {
		t.Fatalf("flush first SEND: %d, %v", n, err)
	}
	if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var first [1]byte
	if _, err := io.ReadFull(peer, first[:]); err != nil || first[0] != prefix[0] {
		t.Fatalf("first byte: %q, %v", first, err)
	}
	if err := stream.End(endpoint, urex.Input); err != nil {
		t.Fatal(err)
	}
	tail, err := io.ReadAll(peer)
	written := 1 + len(tail)
	if err != nil || written > len(prefix) || !bytes.Equal(tail, prefix[1:written]) {
		t.Fatalf("peer received %d bytes, expected a prefix of the first block: %v", written, err)
	}
	want := []urex.SendResult{
		{Done: true, Err: urex.ErrClosed},
		{Done: true, Released: true, Written: written, Err: urex.ErrClosed},
	}
	if !slices.Equal(notices, want) {
		t.Fatalf("receipt notifications: %+v, want %+v", notices, want)
	}
}

func TestByteStreamIdentityEmptyRecordsAndHalfClose(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	var received []byte
	var completed []int
	ends := 0
	var s *urex.ByteStream
	rt, s = streamFixture(t, urex.ByteStreamOptions{
		OnData: func(_ urex.Endpoint, c urex.StreamChunk) {
			if len(c.Bytes()) != cap(c.Bytes()) {
				t.Error("unclipped input")
			}
			received = append(received, c.Bytes()...)
		},
		OnReceipt: func(r urex.Receipt) {
			result, ok := r.Observe()
			if !ok || !result.Done || !result.Released || result.Err != nil {
				t.Errorf("receipt: %+v %v", result, ok)
			}
			completed = append(completed, result.Written)
			if err := r.Return(); err != nil {
				t.Error(err)
			}
		},
		OnEnd: func(_ urex.Endpoint, _ urex.Direction) { ends++ },
	}, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	large := bytes.Repeat([]byte{0xfd}, 16384)
	var want []byte
	for _, data := range [][]byte{nil, {0, 0xff, 3}, nil, large, nil} {
		d, err := s.Borrow(e, len(data))
		if err != nil {
			t.Fatal(err)
		}
		n := copy(d.Bytes(0), data)
		copy(d.Bytes(1), data[n:])
		r, err := d.Commit(len(data))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.TrySend(e, r); err != nil {
			t.Fatal(err)
		}
		want = append(want, data...)
	}
	if err := s.End(e, urex.Output); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return len(completed) == 5 && ends == 1 })
	if completed[0] != 0 || completed[1] != 3 || completed[2] != 0 || completed[3] != len(large) || completed[4] != 0 {
		t.Fatalf("completion order: %v", completed)
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	got, err := io.ReadAll(peer)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("wire: length %d, err %v", len(got), err)
	}
	// These bytes are not a valid BinaryStream record. Raw delivery must not parse them.
	for _, b := range []byte{0xff, 0, 1} {
		if _, err := peer.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
		pollLifetimeUntil(t, rt, func() bool { return len(received) > 0 && received[len(received)-1] == b })
	}
	if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return ends == 2 })
	if !bytes.Equal(received, []byte{0xff, 0, 1}) {
		t.Fatalf("input: %v", received)
	}
}

func TestByteStreamRetainedInputAndProviderIdentity(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var loan urex.InputLoan
	chunks := 0
	opens := 0
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	rt, s := streamFixture(t, urex.ByteStreamOptions{OnOpen: func(urex.Endpoint, urex.Admission) { opens++ }, OnData: func(_ urex.Endpoint, c urex.StreamChunk) {
		chunks++
		if chunks == 1 {
			var err error
			loan, err = c.Retain()
			if err != nil {
				t.Fatal(err)
			}
		}
	}}, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	if _, err := peer.Write([]byte("first")); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return chunks == 1 })
	if _, err := peer.Write([]byte("next")); err != nil {
		t.Fatal(err)
	}
	for range 30 {
		_ = rt.Poll()
	}
	if chunks != 1 || string(loan.Data()) != "first" {
		t.Fatal("retained input overwritten or receive not bounded")
	}
	if err := loan.Return(); err != nil {
		t.Fatal(err)
	}
	if err := loan.Return(); err != urex.ErrClosed {
		t.Fatalf("duplicate return: %v", err)
	}
	pollLifetimeUntil(t, rt, func() bool { return chunks == 2 })
	if opens != 1 {
		t.Fatalf("receive retry reactivated stream: %d", opens)
	}
	d, err := s.Borrow(e, 4)
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.Commit(0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := urex.NewByteStream(urex.ByteStreamOptions{Residents: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.TrySend(e, r); err == nil {
		t.Fatal("cross-provider acceptance")
	}
	if err := r.Return(); err != nil {
		t.Fatal(err)
	}
	if got := testing.AllocsPerRun(100, func() {
		d, err := s.Borrow(e, 8)
		if err != nil {
			panic(err)
		}
		r, err := d.Commit(8)
		if err != nil {
			panic(err)
		}
		if err := r.Return(); err != nil {
			panic(err)
		}
	}); got != 0 {
		t.Fatalf("record allocations: %v", got)
	}
}

func TestByteStreamRejectsConflictingBinding(t *testing.T) {
	s, err := urex.NewByteStream(urex.ByteStreamOptions{Residents: 1})
	if err != nil {
		t.Fatal(err)
	}
	f, err := urex.NewFramed(urex.FramedOptions{Residents: 1})
	if err != nil {
		t.Fatal(err)
	}
	p, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range []urex.RuntimeOptions{
		{Policy: p, Stream: s, Framed: f},
		{Policy: p, Stream: new(urex.ByteStream)},
		{Stream: s},
	} {
		if r, err := urex.NewRuntime(nil, opts); err != urex.ErrInvalidParam {
			if r != nil {
				r.Stop()
			}
			t.Fatalf("binding: %v", err)
		}
	}
}
