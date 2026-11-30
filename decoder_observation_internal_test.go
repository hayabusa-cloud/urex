// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex

import (
	"bytes"
	"testing"

	"code.hybscloud.com/framer"
)

type decoderObservation struct {
	used, data       int
	more, begin, end bool
	length           uint64
}

// Recover the whole prefix from its counts and the remaining payload at its
// last wire offset. Compare with the metadata actually emitted on every call.
func checkChunkMetadata(t *testing.T, trace []decoderObservation, remaining int) {
	t.Helper()
	debts := make([]int, len(trace)+1)
	debts[len(trace)] = remaining
	for i := len(trace) - 1; i >= 0; i-- {
		if q := trace[i]; q.used == q.data {
			debts[i] = q.data + debts[i+1]
		}
	}
	seen := 0
	for i, q := range trace {
		end := !q.more
		begin := q.used > q.data && (q.data > 0 || end || debts[i+1] > 0)
		length := uint64(0)
		if begin || end || q.data > 0 {
			length = uint64(seen + q.data + debts[i+1])
		}
		if q.begin != begin || q.end != end || q.length != length {
			t.Fatalf("visit %d of %v with final debt %d: recovered (%t,%t,%d)", i, trace, remaining, begin, end, length)
		}
		seen += q.data
		if end {
			seen = 0
		}
	}
}

// Exercise every partition of three short streams through the owner. The wire
// offsets determine the expected events independently of either Go decoder.
func TestFramedBoundaryObservations(t *testing.T) {
	var perCall, fromBoundary [9][2]bool
	var begin, end bool
	var length uint64
	var payload []byte
	calls := 0
	f, _, e := nativeStateOptions(t, FramedOptions{Residents: 1, MaxMessage: 2, Quantum: 1,
		OnChunk: func(_ Endpoint, c InputChunk) {
			calls++
			if c.Begin != begin || c.End != end || c.Length != length || !bytes.Equal(c.Data, payload) || cap(c.Data) != len(payload) {
				t.Fatalf("callback (%t,%t,%d,%x), want (%t,%t,%d,%x)", c.Begin, c.End, c.Length, c.Data, begin, end, length, payload)
			}
		}})
	conn := &f.conns[e.slot]
	for _, header := range [][]byte{{1}, {0xfe, 0, 1}, {0xff, 0, 0, 0, 0, 0, 0, 1}} {
		// A one-byte payload, an empty frame, then a two-byte payload.
		w := len(header)
		wire := append(append([]byte{}, header...), 0x2a, 0, 2, 0x51, 0x52)
		headers := [...]int{w, w + 2, w + 3}
		ends := [...]int{w + 1, w + 2, w + 5}
		for mask := range 1 << (len(wire) - 1) {
			d, err := framer.NewDecoder(nil, 2)
			if err != nil {
				t.Fatal(err)
			}
			var previous decoderObservation
			var trace []decoderObservation
			at, frame, headerBytes := 0, 0, 0
			for cut := 1; cut <= len(wire); cut++ {
				if cut < len(wire) && mask&(1<<(cut-1)) == 0 {
					continue
				}
				buf, err := f.inputBuffer(conn)
				if err != nil || len(buf) < cut-at {
					t.Fatalf("receive at %d: %v", at, err)
				}
				copy(buf, wire[at:cut])
				conn.receiving.phase = inputInFlight
				f.inputComplete(conn, cut-at)
				for at < cut {
					stop := min(cut, ends[frame])
					begin, end = at < headers[frame] && headers[frame] <= stop, stop == ends[frame]
					length = uint64(ends[frame] - headers[frame])
					payload = wire[min(stop, max(at, headers[frame])):stop]
					n, chunk, status := d.Decode(wire[at:cut])
					if n != stop-at || chunk.Begin != begin || chunk.End != end || !bytes.Equal(chunk.Data, payload) ||
						(end && status != nil) || (!end && status != framer.ErrMore) {
						t.Fatalf("decoder mismatch at width %d, mask %x, offset %d", w, mask, at)
					}
					cursor := conn.cursor
					calls = 0
					if !f.decode(conn) || conn.cursor-cursor != n || (calls == 1) != (begin || end || len(payload) > 0) || calls > 1 {
						t.Fatalf("owner mismatch at width %d, mask %x, offset %d", w, mask, at)
					}
					q := decoderObservation{n, len(payload), status == framer.ErrMore, chunk.Begin, chunk.End, chunk.Length}
					trace = append(trace, q)
					debt := 0
					if stop >= headers[frame] {
						debt = ends[frame] - stop
					}
					checkChunkMetadata(t, trace, debt)
					if previous.more && previous.data == 0 && previous.begin != (q.used == q.data) {
						t.Fatalf("successor failed to recover Begin at width %d, mask %x, offset %d", w, mask, at)
					}
					if q.more && q.data == 0 {
						headerBytes += n
						flag := 0
						if q.begin {
							flag = 1
						}
						perCall[n][flag], fromBoundary[headerBytes][flag] = true, true
					} else {
						headerBytes = 0
					}
					previous = q
					at = stop
					if end {
						frame++
					}
				}
			}
		}
	}
	for k := 1; k <= 8; k++ {
		both := [2]bool{true, true}
		if (perCall[k] == both) != (k < 8) || (fromBoundary[k] == both) != (k == 1 || k == 3) {
			t.Fatalf("%d header bytes: per call %v, from frame boundary %v", k, perCall[k], fromBoundary[k])
		}
	}
}

func TestFramedThreeByteLengthAlphabet(t *testing.T) {
	const limit = 16384
	var got decoderObservation
	calls := 0
	f, _, endpoint := nativeStateOptions(t, FramedOptions{Residents: 1, MaxMessage: limit, Quantum: 1,
		OnChunk: func(_ Endpoint, c InputChunk) {
			calls++
			got = decoderObservation{begin: c.Begin, end: c.End, length: c.Length, data: len(c.Data)}
		}})
	c := &f.conns[endpoint.slot]
	d, err := framer.NewDecoder(nil, limit)
	if err != nil {
		t.Fatal(err)
	}
	visit := func(input []byte, length int, begin, end bool, payload int) {
		t.Helper()
		n, chunk, status := d.Decode(input)
		if n != len(input) || (end && status != nil) || (!end && status != framer.ErrMore) ||
			chunk.Begin != begin || chunk.End != end || len(chunk.Data) != payload || chunk.Length != uint64(length) {
			t.Fatalf("decoder on %x: consumed %d, status %v, chunk %+v, want length %d", input, n, status, chunk, length)
		}
		buf, err := f.inputBuffer(c)
		if err != nil {
			t.Fatal(err)
		}
		copy(buf, input)
		c.receiving.phase = inputInFlight
		f.inputComplete(c, n)
		cursor := c.cursor
		calls = 0
		if !f.decode(c) || c.cursor-cursor != n {
			t.Fatalf("owner did not consume %d bytes", n)
		}
		if begin || end || payload != 0 {
			if calls != 1 || got.begin != begin || got.end != end || got.length != uint64(length) || got.data != payload {
				t.Fatalf("owner on %x: %d calls, want (%t,%t,%d,%d)", input, calls, begin, end, length, payload)
			}
		} else if calls != 0 {
			t.Fatal("partial header issued a callback")
		}
	}
	for length := 0; length <= limit; length++ {
		// Each choice starts an independent stream at a known boundary.
		c.decoder.Reset()
		d.Reset()
		if length == 0 {
			visit([]byte{0xff, 0, 0}, 0, false, false, 0)
			continue
		}
		visit([]byte{0xfe, byte(length >> 8), byte(length)}, length, true, false, 0)
		visit([]byte{0x41}, length, false, length == 1, 1)
		if length > 1 {
			visit([]byte{0x42}, length, false, length == 2, 1)
		}
	}
}
