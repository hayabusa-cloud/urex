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
	first := copy(d.Bytes(0), source)
	copy(d.Bytes(1), source[first:])
	record, err := d.Commit(committed)
	if err != nil {
		t.Fatal(err)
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
