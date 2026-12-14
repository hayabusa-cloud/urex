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
	"testing"
	"time"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/iobuf"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func assemblyWire(payload []byte) []byte {
	var header [framer.MaxHeaderSize]byte
	n, _ := framer.EncodeHeader(header[:], uint64(len(payload)), nil)
	return append(append([]byte(nil), header[:n]...), payload...)
}

func takeAssemblyMessage(t *testing.T, rt *urex.Runtime, q urex.Inbox) urex.Message {
	t.Helper()
	var m urex.Message
	pollLifetimeUntil(t, rt, func() bool {
		var err error
		m, err = q.Take()
		if err != nil && err != urex.ErrWouldBlock {
			t.Fatal(err)
		}
		return err == nil
	})
	return m
}

func assertMessage(t *testing.T, m urex.Message, data []byte) {
	t.Helper()
	off := 0
	for i := range m.Segments() {
		part := m.Bytes(i)
		if len(part) != cap(part) || !bytes.Equal(part, data[off:off+len(part)]) {
			t.Fatal("message bytes or capacity changed")
		}
		off += len(part)
	}
	if m.Len() != len(data) || off != len(data) {
		t.Fatal("message length changed")
	}
}

func TestAssemblyTCPRetentionAndGracefulEOF(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	var f *urex.Framed
	var p *urex.Policy[int]
	rt, f, p = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: 2, InboxSlots: 1}, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	q, err := f.Inbox(e)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte{0x35, 0x97}, 7500)
	if _, err := peer.Write(assemblyWire(payload)); err != nil {
		t.Fatal(err)
	}
	first := takeAssemblyMessage(t, rt, q)
	if _, err := peer.Write([]byte{0}); err != nil {
		t.Fatal(err)
	}
	second := takeAssemblyMessage(t, rt, q)
	if second.Len() != 0 {
		t.Fatal("empty message lost")
	}
	if _, err := peer.Write(assemblyWire([]byte("next"))); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		_ = rt.Poll()
	}
	if _, err := q.Take(); err != urex.ErrWouldBlock {
		t.Fatal("consumer ownership failed to bound admission")
	}
	assertMessage(t, first, payload)
	if err := second.Return(); err != nil {
		t.Fatal(err)
	}
	third := takeAssemblyMessage(t, rt, q)
	assertMessage(t, third, []byte("next"))
	if err := third.Return(); err != nil {
		t.Fatal(err)
	}
	if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool {
		_, err := q.Take()
		if err != nil && err != urex.ErrWouldBlock && err != io.EOF {
			t.Fatal(err)
		}
		return err == io.EOF
	})
	if err := f.End(e, urex.Output); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		_ = rt.Poll()
	}
	assertMessage(t, first, payload)
	if err := rt.Shutdown(); !errors.Is(err, urex.ErrDrainTimeout) {
		t.Fatalf("held consumer: %v", err)
	}
	if p.Stats().Residents != 1 {
		t.Fatal("retired consumer-held bytes")
	}
	if err := first.Return(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Take(); err != io.EOF {
		t.Fatalf("EOF observation: %v", err)
	}
}

func TestAssemblyMessageReturnDuringReceipt(t *testing.T) {
	for _, last := range []string{"empty", "payload"} {
		t.Run(last, func(t *testing.T) {
			var rt *urex.Runtime
			var policy *urex.Policy[int]
			var e urex.Endpoint
			var messages [3]urex.Message
			var pending [2]urex.Receipt
			var notices, finalized int
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
			options := urex.FramedOptions{Residents: 1, Messages: 3, MaxMessage: 9000, OnReceipt: func(r urex.Receipt) {
				if notices >= len(pending) || pending[notices] != r {
					t.Fatalf("unexpected receipt at notification %d", notices)
				}
				if notices == 0 {
					if err := messages[0].Return(); err != nil {
						t.Fatal(err)
					}
					before := policy.Stats().Used
					if err := messages[0].Return(); err != urex.ErrClosed || policy.Stats().Used != before {
						t.Fatalf("copied message returned twice: %v", err)
					}
					if err := pending[1].Return(); err != urex.ErrWouldBlock {
						t.Fatalf("queued sibling return: %v", err)
					}
					assertMessage(t, messages[1], []byte{'s'})
				}
				notices++
				if err := r.Return(); err != nil {
					t.Fatal(err)
				}
			}}
			var f *urex.Framed
			rt, f, policy = nativePolicyFixture(t, options, h, func(o *urex.PolicyOptions[int]) {
				o.Finalize = func(*int) { finalized++ }
			})
			peer := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
			q, err := f.Inbox(e)
			if err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte{'p'}, 9000)
			wire := append(assemblyWire(payload), 1, 's', 0)
			if _, err := peer.Write(wire); err != nil {
				t.Fatal(err)
			}
			for i := range messages {
				messages[i] = takeAssemblyMessage(t, rt, q)
			}
			assertMessage(t, messages[0], payload)
			assertMessage(t, messages[2], nil)
			if messages[0].Segments() != 2 || messages[2].Segments() != 0 {
				t.Fatal("expected one two-block message and one empty message")
			}
			for i := range pending {
				pending[i], err = f.TrySend(e, nativeRecord(t, f, e, []byte{'r'}))
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := f.Abort(e); err != nil || notices != len(pending) {
				t.Fatalf("stop: %v, notifications %d", err, notices)
			}
			// Settlement refunds the control reservation. The held payload keeps
			// the input backing reservation, which owns the other two requests.
			pollLifetimeUntil(t, rt, func() bool { return policy.Stats().Used.Requests == 2 })
			first, remaining := messages[1], messages[2]
			want := urex.Resources{Records: 1, Spans: 3, Waiters: 1}
			if last == "payload" {
				first, remaining = remaining, first
				want.Bytes, want.Blocks, want.Requests = 9*iobuf.BufferSizeMedium, 9, 2
			}
			if err := first.Return(); err != nil {
				t.Fatal(err)
			}
			if got := policy.Stats(); got.Used != want || got.Residents != 1 || finalized != 0 {
				t.Fatalf("holding %s: %+v, finalizers %d", last, got, finalized)
			}
			if err := remaining.Return(); err != nil {
				t.Fatal(err)
			}
			if got := policy.Stats(); got.Used != (urex.Resources{}) || got.Residents != 0 || finalized != 1 {
				t.Fatalf("after last return: %+v, finalizers %d", got, finalized)
			}
		})
	}
}

func TestAssemblyDeadlineStartsOnPartialHeader(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var cause error
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	h.OnError(func(_ context.Context, err error) {
		if err == urex.ErrDeadline {
			cause = err
		}
	})
	var f *urex.Framed
	var p *urex.Policy[int]
	rt, f, p = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: 1, AssemblyTimeout: 15 * time.Millisecond}, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	q, _ := f.Inbox(e)
	if err := p.Deadline(e, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Write([]byte{254}); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return cause != nil })
	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Take(); err != urex.ErrDeadline {
		t.Fatalf("terminal cause: %v", err)
	}
	if p.Stats().Used != (urex.Resources{}) {
		t.Fatal("partial header reservation leaked")
	}
}

func TestAssemblyTruncationAndOversize(t *testing.T) {
	for _, tc := range []struct {
		name string
		wire []byte
		want error
	}{
		{"header", []byte{254, 0}, io.ErrUnexpectedEOF},
		{"body", []byte{3, 'a'}, io.ErrUnexpectedEOF},
		{"oversize", []byte{9}, framer.ErrTooLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rt *urex.Runtime
			var e urex.Endpoint
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
			var f *urex.Framed
			rt, f, _ = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: 1, MaxMessage: 8}, h)
			peer := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
			q, _ := f.Inbox(e)
			if _, err := peer.Write(tc.wire); err != nil {
				t.Fatal(err)
			}
			if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool {
				_, err := q.Take()
				if err == urex.ErrWouldBlock {
					return false
				}
				if !errors.Is(err, tc.want) {
					t.Fatalf("cause %v, want %v", err, tc.want)
				}
				return true
			})
		})
	}
}

func TestAssemblyProfileAdmission(t *testing.T) {
	for _, o := range []urex.FramedOptions{
		{Messages: -1}, {InputBlocks: -1}, {InboxSlots: 1},
		{AssemblyTimeout: time.Second}, {Messages: 1, InboxSlots: 2},
		{Messages: 1, InputBlocks: 2}, {Messages: 1, AssemblyTimeout: -time.Second},
		{Messages: 1, OnChunk: func(urex.Endpoint, urex.InputChunk) {}},
		{Messages: int(^uint(0) >> 1)},
	} {
		if _, err := urex.NewFramed(o); err != urex.ErrInvalidParam {
			t.Fatalf("invalid profile accepted: %+v: %v", o, err)
		}
	}
	for _, count := range []int{-1, int(^uint(0) >> 1)} {
		if _, err := urex.NewPolicy(urex.PolicyOptions[int]{Residents: 1, Observations: count}); err != urex.ErrInvalidParam {
			t.Fatal("invalid observation capacity accepted")
		}
	}
}

func TestAssemblyBindingReservations(t *testing.T) {
	f, err := urex.NewFramed(urex.FramedOptions{Residents: 1, Messages: 1, MaxMessage: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ ordinary, control int }{{0, 1}, {1, 2}, {2, 0}, {2, 1}} {
		p, err := urex.NewPolicy(urex.PolicyOptions[int]{
			Residents: 1, Reservations: tc.ordinary + tc.control, ControlReservations: tc.control,
			Budget:         urex.Resources{Bytes: iobuf.BufferSizeMedium, Blocks: 1, Requests: 4, Records: 1, Spans: 1, Waiters: 1},
			ControlReserve: urex.Resources{Requests: 2},
		})
		if err != nil {
			t.Fatal(err)
		}
		rt, err := urex.NewRuntime(nil, urex.RuntimeOptions{Policy: p, Framed: f, Options: []uring.OptionFunc{bindingTestRing}})
		if rt != nil {
			rt.Stop()
		}
		if tc.ordinary < 2 || tc.control < 1 {
			if rt != nil || err != urex.ErrInvalidParam {
				t.Fatalf("claims %+v: runtime=%p err=%v", tc, rt, err)
			}
		} else if err != nil || rt == nil {
			t.Fatalf("minimum claims %+v: runtime=%p err=%v", tc, rt, err)
		}
	}
}

func TestAssemblyMinimumInputBlocks(t *testing.T) {
	for _, tc := range []struct{ limit, spans int }{
		{1, 1}, {2, 2}, {8192, 2}, {8193, 2}, {8194, 3}, {16384, 3},
	} {
		const messages = 2
		o := urex.FramedOptions{Residents: 1, Messages: messages, MaxMessage: tc.limit, InputBlocks: messages * tc.spans}
		if _, err := urex.NewFramed(o); err != nil {
			t.Fatalf("limit %d, %d input blocks: %v", tc.limit, o.InputBlocks, err)
		}
		o.InputBlocks--
		if _, err := urex.NewFramed(o); err != urex.ErrInvalidParam {
			t.Fatalf("limit %d, %d input blocks: %v", tc.limit, o.InputBlocks, err)
		}
	}
}

func TestAssemblyDisjointRetainedSpans(t *testing.T) {
	const block = iobuf.BufferSizeMedium
	const limit, spans, messages = 2 * block, 3, 2
	var rt *urex.Runtime
	var e urex.Endpoint
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	var f *urex.Framed
	var p *urex.Policy[int]
	rt, f, p = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: messages, MaxMessage: limit, InboxSlots: 1}, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	q, err := f.Inbox(e)
	if err != nil {
		t.Fatal(err)
	}
	var wire []byte
	var bodies [messages][]byte
	var padding int
	for i := range messages {
		bodies[i] = bytes.Repeat([]byte{byte(i + 1)}, limit)
		frame := assemblyWire(bodies[i])
		header := len(frame) - limit
		// A zero byte is a complete empty frame. Its immediate return advances
		// the next payload to the last byte of a fresh block.
		empty := i*spans*block + block - 1 - header - len(wire)
		padding += empty
		wire = append(wire, make([]byte, empty)...)
		wire = append(wire, frame...)
	}
	if n, err := peer.Write(wire); err != nil || n != len(wire) {
		t.Fatal(n, err)
	}
	var held []urex.Message
	t.Cleanup(func() {
		for _, m := range held {
			_ = m.Return()
		}
	})
	empties := 0
	for range padding + messages {
		m := takeAssemblyMessage(t, rt, q)
		if m.Len() == 0 {
			if m.Segments() != 0 {
				t.Fatal("empty frame retained backing")
			}
			if err := m.Return(); err != nil {
				t.Fatal(err)
			}
			empties++
			continue
		}
		if m.Segments() != spans || len(m.Bytes(0)) != 1 || len(m.Bytes(1)) != block || len(m.Bytes(2)) != block-1 {
			t.Fatalf("unexpected retained segmentation: %d spans", m.Segments())
		}
		held = append(held, m)
	}
	if empties != padding || p.Stats().Used.Blocks != messages*spans {
		t.Fatalf("empty frames %d/%d, held backing %d", empties, padding, p.Stats().Used.Blocks)
	}
	for i, m := range held {
		assertMessage(t, m, bodies[i])
		if err := m.Return(); err != nil {
			t.Fatal(err)
		}
	}
	held = nil
}
