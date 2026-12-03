// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

func TestFramedZeroWrittenHeader(t *testing.T) {
	for _, tc := range []struct {
		size   int
		header []byte
	}{{253, []byte{253}}, {254, []byte{254, 0, 254}}} {
		for _, cut := range []string{"queued", "header"} {
			t.Run(strconv.Itoa(tc.size)+"/"+cut, func(t *testing.T) {
				var rt *urex.Runtime
				var e urex.Endpoint
				var conn urex.Conn
				var closed bool
				h := new(urex.ServeMux)
				h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { conn = c; e, _ = rt.Endpoint(c) })
				h.OnClose(func(_ context.Context, fd int32) { closed = fd == int32(conn) })
				rt, frames, _ := nativeFixture(t, urex.FramedOptions{Residents: 1}, h)
				peer := lifetimeClient(t, rt)
				pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
				receipt, err := frames.TrySend(e, nativeRecord(t, frames, e, make([]byte, tc.size)))
				if err != nil {
					t.Fatal(err)
				}
				if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if cut == "header" {
					// Flush only the posted header. Until its completion is
					// dispatched the owner cannot post a payload request.
					if err := rt.Poll(); err != nil {
						t.Fatal(err)
					}
					if n, err := rt.Ring().WaitExtended(nil); err != nil || n != 0 {
						t.Fatal(n, err)
					}
					got := make([]byte, len(tc.header))
					if _, err := io.ReadFull(peer, got); err != nil || !bytes.Equal(got, tc.header) {
						t.Fatalf("peer header %x, want %x, error %v", got, tc.header, err)
					}
				}
				if err := rt.Close(conn); err != nil {
					t.Fatal(err)
				}
				pollLifetimeUntil(t, rt, func() bool { return closed })
				if tail, err := io.ReadAll(peer); err != nil || len(tail) != 0 {
					t.Fatalf("unexpected peer suffix %x, error %v", tail, err)
				}
				result, ok := receipt.Observe()
				want := urex.SendResult{Done: true, Released: true, Err: urex.ErrClosed}
				if !ok || result != want {
					t.Fatalf("settled receipt %+v, present %t, want %+v", result, ok, want)
				}
				if err := receipt.Return(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestFramedDelayedOffer(t *testing.T) {
	connected, ended := false, false
	var frames *urex.Framed
	var e urex.Endpoint
	var first, waiting, replacement urex.Receipt
	h := new(urex.ServeMux)
	h.OnConnect(func(context.Context, urex.Conn) { connected = true })
	rt, frames, _ := nativeFixture(t, urex.FramedOptions{
		Residents: 1, Records: 3, Blocks: 4,
		OnReceipt: func(r urex.Receipt) {
			if r != first {
				return
			}
			if got, ok := waiting.Observe(); !ok || got.Done || got.Released {
				t.Fatalf("waiting receipt at predecessor completion = %+v (present %t)", got, ok)
			}
			if got, ok := r.Observe(); !ok || got != (urex.SendResult{Done: true, Released: true, Written: 1}) {
				t.Fatalf("predecessor receipt = %+v (present %t)", got, ok)
			}
			if err := r.Return(); err != nil {
				t.Fatal(err)
			}
			// All three rows and four blocks were occupied. Only this predecessor's
			// row and block can supply the new frame while the original still waits.
			next := nativeRecord(t, frames, e, []byte("rr"))
			var err error
			if replacement, err = frames.TrySend(e, next); err != nil {
				t.Fatal(err)
			}
		},
		OnEnd: func(_ urex.Endpoint, dir urex.Direction) { ended = ended || dir == urex.Output },
	}, h)
	listener := lifetimePeer(t)
	conn, err := rt.Connect("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	e, ok := rt.Endpoint(conn)
	if !ok {
		t.Fatal("missing pending endpoint")
	}
	payload := append(bytes.Repeat([]byte{0x51}, 8192), 0xa7)
	original := nativeRecord(t, frames, e, payload)
	if r, err := frames.TrySend(e, original); err != urex.ErrNotConnected || r != (urex.Receipt{}) {
		t.Fatalf("pending offer returned receipt %v and error %v", r, err)
	}
	stale := nativeRecord(t, frames, e, []byte{'x'})
	if err := stale.Return(); err != nil {
		t.Fatal(err)
	}
	// Borrow takes the head of the free record list, just returned by stale.
	sibling := nativeRecord(t, frames, e, []byte{'s'})
	middle := nativeRecord(t, frames, e, []byte{'m'})
	pollLifetimeUntil(t, rt, func() bool { return connected })
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if r, err := frames.TrySend(e, stale); err != urex.ErrClosed || r != (urex.Receipt{}) {
		t.Fatalf("returned handle offered its replacement, receipt %v and error %v", r, err)
	}
	first, err = frames.TrySend(e, sibling)
	if err != nil {
		t.Fatal(err)
	}
	second, err := frames.TrySend(e, middle)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err = frames.TrySend(e, original)
	if err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return replacement != (urex.Receipt{}) })
	if err := frames.End(e, urex.Output); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return ended })
	for i, frame := range []struct {
		receipt urex.Receipt
		written int
	}{{second, 1}, {waiting, len(payload)}, {replacement, 2}} {
		want := urex.SendResult{Done: true, Released: true, Written: frame.written}
		if got, ok := frame.receipt.Observe(); !ok || got != want {
			t.Fatalf("receipt %d = %+v (present %t), want %+v", i, got, ok, want)
		}
		if err := frame.receipt.Return(); err != nil {
			t.Fatal(err)
		}
	}
	if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	wire, err := io.ReadAll(peer)
	want := append([]byte{1, 's', 1, 'm', 254, 0x20, 0x01}, payload...)
	want = append(want, 2, 'r', 'r')
	if err != nil || !bytes.Equal(wire, want) {
		t.Fatalf("delayed wire differs, got %d bytes, want %d, error %v", len(wire), len(want), err)
	}
}

func TestFramedSiblingWritePreservesPrefix(t *testing.T) {
	var rt *urex.Runtime
	var e urex.Endpoint
	var outputEnded bool
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	opts := urex.FramedOptions{Residents: 1, Blocks: 4, Records: 3, OnEnd: func(_ urex.Endpoint, dir urex.Direction) {
		outputEnded = outputEnded || dir == urex.Output
	}}
	rt, frames, _ := nativeFixture(t, opts, h)
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })

	for _, size := range []int{0, 1, 8191, 8192, 8193, 16384} {
		draft, err := frames.Borrow(e, size)
		if err != nil {
			t.Fatal(err)
		}
		for segment := -1; segment <= 2; segment++ {
			view := draft.Bytes(segment)
			want := 0
			if segment >= 0 && segment < 2 {
				want = min(8192, max(0, size-segment*8192))
			}
			if len(view) != want || cap(view) != want || (view == nil) != (want == 0) {
				t.Fatalf("borrow %d segment %d: length %d capacity %d nil %t, want %d", size, segment, len(view), cap(view), view == nil, want)
			}
		}
		if err := draft.Abort(); err != nil {
			t.Fatal(err)
		}
		if draft.Bytes(0) != nil {
			t.Fatal("aborted draft still exposes a segment")
		}
	}

	const size = 9000
	const committed = 8201
	source := make([]byte, size)
	for i := range source {
		source[i] = byte(i*7 + i/8192 + 1)
	}
	d, err := frames.Borrow(e, size)
	if err != nil {
		t.Fatal(err)
	}
	for segment := range 2 {
		view := d.Bytes(segment)
		start := segment * 8192
		mid := len(view) / 2
		copy(view[:mid], source[start:start+mid])
		// Appending within the returned capacity fills the same backing.
		filled := append(view[:mid], source[start+mid:start+len(view)]...)
		if &filled[0] != &view[0] {
			t.Fatalf("segment %d append allocated new backing", segment)
		}
		// Both segments contribute these four overwritten bytes to the short commit.
		copy(filled[1:5], view[:4])
		for j := 4; j > 0; j-- {
			source[start+j] = source[start+j-1]
		}
	}
	record, err := d.Commit(committed)
	if err != nil {
		t.Fatal(err)
	}
	if d.Bytes(0) != nil || d.Bytes(1) != nil {
		t.Fatal("committed draft still exposes a segment")
	}
	receipt, err := frames.TrySend(e, record)
	if err != nil {
		t.Fatal(err)
	}
	// Post the header, then issue and return two sibling drafts before
	// polling the selected record's first payload target.
	if err := rt.Poll(); err != nil {
		t.Fatal(err)
	}
	for _, fill := range []byte{0x5b, 0xe3} {
		sibling, err := frames.Borrow(e, size)
		if err != nil {
			t.Fatal(err)
		}
		for seg := range 2 {
			part := sibling.Bytes(seg)
			for i := range part {
				part[i] = fill
			}
		}
		if err := sibling.Abort(); err != nil {
			t.Fatal(err)
		}
	}
	if err := frames.End(e, urex.Output); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return outputEnded })
	if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(peer)
	want := append([]byte{254, 0x20, 0x09}, source[:committed]...)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("wire differs from the committed frame, got %d bytes, want %d, error %v", len(got), len(want), err)
	}
	result, ok := receipt.Observe()
	if !ok || !result.Done || !result.Released || result.Err != nil || result.Written != committed {
		t.Fatalf("settled receipt %+v, present %t", result, ok)
	}
	if err := receipt.Return(); err != nil {
		t.Fatal(err)
	}
}
