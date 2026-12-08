// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"io"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

func TestDecoderBorrowedSpans(t *testing.T) {
	wire := [44]byte{0: 2, 8: 1, 16: 7, 24: 37, 32: 11, 36: 8, 40: 5, 41: 'a', 42: 'b', 43: 'c'}
	allocs := testing.AllocsPerRun(100, func() {
		var d framed.Decoder
		if _, ok, err := d.Consume(framer.Chunk{Length: 44, Begin: true, Data: wire[:40]}); err != nil || ok {
			t.Fatalf("partial header: emitted %t, err %v", ok, err)
		}
		for _, span := range []struct{ from, to, body int }{{40, 43, 41}, {43, 44, 43}} {
			f, ok, err := d.Consume(framer.Chunk{Length: 44, Data: wire[span.from:span.to], End: span.to == 44})
			if err != nil || !ok || f.Kind != interest.Update || f.Generation != 1 || f.Revision != 7 ||
				f.Key != 37 || f.Observation != 11 || f.Total != 8 || f.Offset != 5+uint32(span.body-41) ||
				len(f.Data) != span.to-span.body || cap(f.Data) != len(f.Data) || &f.Data[0] != &wire[span.body] {
				t.Fatalf("bytes [%d:%d]: %+v, emitted %t, err %v", span.from, span.to, f, ok, err)
			}
		}
		if err := d.Finish(); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("decoding a split message allocated %v times", allocs)
	}
}

func TestDecoderMarkerAtEnd(t *testing.T) {
	var d framed.Decoder
	for _, marker := range [][41]byte{{0: 4, 8: 1, 16: 7}, {0: 5, 8: 2}} {
		if _, ok, err := d.Consume(framer.Chunk{Length: 41, Begin: true, Data: marker[:]}); err != nil || ok {
			t.Fatalf("before End: emitted %t, err %v", ok, err)
		}
		f, ok, err := d.Consume(framer.Chunk{Length: 41, End: true})
		if err != nil || !ok || f.Kind != interest.Kind(marker[0]) || f.Generation != uint64(marker[8]) ||
			f.Revision != uint64(marker[16]) || len(f.Data) != 0 {
			t.Fatalf("at End: %+v, emitted %t, err %v", f, ok, err)
		}
	}
	if err := d.Finish(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.Consume(framer.Chunk{}); err != io.EOF || ok {
		t.Fatalf("after Finish: emitted %t, err %v", ok, err)
	}
}

func TestDecoderValidatesAtLastHeaderByte(t *testing.T) {
	for _, offset := range []byte{0, 1} {
		// BinaryStream length, Update header, one value byte. Only the offset differs.
		wire := [43]byte{0: 42, 1: 2, 9: 1, 17: 7, 25: 37, 33: 11, 37: 1, 41: offset, 42: 'x'}
		var stream framer.Decoder
		var d framed.Decoder
		feed := func(p []byte, want error) (framed.Fragment, bool, error) {
			t.Helper()
			n, chunk, err := stream.Decode(p)
			if n != len(p) || err != want {
				t.Fatalf("offset %d: BinaryStream consumed %d of %d bytes, err %v, want %v", offset, n, len(p), err, want)
			}
			return d.Consume(chunk)
		}
		if _, ok, err := feed(wire[:41], framer.ErrMore); ok || err != nil {
			t.Fatalf("offset %d: shared prefix emitted %t, err %v", offset, ok, err)
		}
		_, ok, err := feed(wire[41:42], framer.ErrMore)
		if offset == 1 {
			if final := d.Finish(); ok || err != interest.ErrSequence || final != interest.ErrSequence {
				t.Fatalf("invalid offset at last header byte: emitted %t, Consume %v, Finish %v", ok, err, final)
			}
			continue
		}
		if ok || err != nil {
			t.Fatalf("valid header before payload: emitted %t, err %v", ok, err)
		}
		f, ok, err := feed(wire[42:], nil)
		if !ok || err != nil || f.Offset != 0 || len(f.Data) != 1 || &f.Data[0] != &wire[42] {
			t.Fatalf("valid payload: %+v, emitted %t, err %v", f, ok, err)
		}
		if err := d.Finish(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDecoderTerminalErrors(t *testing.T) {
	marker := [41]byte{0: 4, 8: 1, 16: 7}
	// The first body byte fits the value; the full declared extent does not.
	update := [42]byte{0: 2, 8: 1, 16: 7, 24: 37, 32: 11, 36: 1, 41: 'a'}
	for _, tc := range []struct {
		name           string
		chunk          framer.Chunk
		consume, final error
	}{
		{"missing End", framer.Chunk{Begin: true, Length: 41, Data: marker[:]}, nil, io.ErrUnexpectedEOF},
		{"checkpoint declares payload", framer.Chunk{Begin: true, Length: 42, Data: marker[:]}, interest.ErrSequence, interest.ErrSequence},
		{"early End", framer.Chunk{Begin: true, End: true, Length: 41, Data: marker[:40]}, interest.ErrSequence, interest.ErrSequence},
		{"oversized extent", framer.Chunk{Begin: true, Length: 43, Data: update[:]}, interest.ErrSequence, interest.ErrSequence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d framed.Decoder
			if _, ok, err := d.Consume(tc.chunk); ok || err != tc.consume {
				t.Fatalf("Consume: emitted %t, err %v, want %v", ok, err, tc.consume)
			}
			if err := d.Finish(); err != tc.final {
				t.Fatalf("Finish: %v, want %v", err, tc.final)
			}
			if _, ok, err := d.Consume(framer.Chunk{}); ok || err != tc.final {
				t.Fatalf("subsequent Consume: emitted %t, err %v, want %v", ok, err, tc.final)
			}
		})
	}
}
