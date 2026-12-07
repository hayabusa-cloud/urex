// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"bytes"
	"io"
	"math"
	"testing"

	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

func TestPeerFragment(t *testing.T) {
	wire := []byte{
		2, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16,
		17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32,
		37, 38, 39, 40, 33, 34, 35, 36, 0xfa, 0xfb, 0xfc,
	}
	want := framed.Fragment{
		Kind:     interest.Update,
		Position: interest.Position{Generation: 0x0102030405060708, Revision: 0x090a0b0c0d0e0f10},
		Key:      0x1112131415161718, Observation: 0x191a1b1c1d1e1f20,
		Total: 0x25262728, Offset: 0x21222324, Data: []byte{0xfa, 0xfb, 0xfc},
	}
	storage := append(bytes.Clone(wire), 0xdd)
	got, err := framed.Decode(storage[:len(wire)])
	if err != nil || got.Kind != want.Kind || got.Position != want.Position ||
		got.Key != want.Key || got.Observation != want.Observation ||
		got.Total != want.Total || got.Offset != want.Offset || !bytes.Equal(got.Data, want.Data) {
		t.Fatalf("decoded peer message = %+v, %v", got, err)
	}
	if cap(got.Data) != len(got.Data) || &got.Data[0] != &storage[41] {
		t.Fatal("decoded data must borrow exactly the payload")
	}
	for split := 0; split <= len(wire); split++ {
		first := bytes.Repeat([]byte{0xdd}, split+1)
		second := bytes.Repeat([]byte{0xdd}, len(wire)-split+1)
		n, err := want.Encode(first[:split], second)
		if err != nil || n != len(wire) || !bytes.Equal(first[:split], wire[:split]) ||
			!bytes.Equal(second[:n-split], wire[split:]) || first[split] != 0xdd || second[n-split] != 0xdd {
			t.Fatalf("split %d: wrote %x and %x, n = %d, err = %v", split, first, second, n, err)
		}
	}
}

func TestHeaderOnlyEvents(t *testing.T) {
	for _, tc := range []struct {
		kind interest.Kind
		wire [41]byte
	}{
		{interest.Enter, [41]byte{0: 1, 8: 1, 16: 7, 24: 37, 32: 11}},
		{interest.Update, [41]byte{0: 2, 8: 1, 16: 7, 24: 37, 32: 11}},
		{interest.Leave, [41]byte{0: 3, 8: 1, 16: 7, 24: 37, 32: 11}},
		{interest.Checkpoint, [41]byte{0: 4, 8: 1, 16: 7}},
		{interest.Reset, [41]byte{0: 5, 8: 2}},
	} {
		f, err := framed.Decode(tc.wire[:])
		if err != nil || f.Kind != tc.kind || len(f.Data) != 0 || cap(f.Data) != 0 {
			t.Fatalf("kind %d: decoded %+v, %v", tc.kind, f, err)
		}
		e := interest.Event{Kind: f.Kind, Position: f.Position, Key: f.Key, Observation: f.Observation}
		f, last, err := framed.Split(e, 0, framed.HeaderSize)
		if err != nil || !last || cap(f.Data) != 0 {
			t.Fatalf("kind %d: split %+v, last %t, err %v", tc.kind, f, last, err)
		}
		dst := bytes.Repeat([]byte{0xdd}, 42)
		if n, err := f.Encode(dst, nil); err != nil || n != 41 || !bytes.Equal(dst[:41], tc.wire[:]) || dst[41] != 0xdd {
			t.Fatalf("kind %d: encoded %x, n = %d, err = %v", tc.kind, dst, n, err)
		}
	}
}

func TestMaximumFragment(t *testing.T) {
	data := make([]byte, 16*1024-41)
	for i := range data {
		data[i] = byte(i % 251)
	}
	f := framed.Fragment{Kind: interest.Enter, Position: interest.Position{Generation: 1, Revision: 7},
		Key: 37, Observation: 11, Total: math.MaxUint32, Offset: math.MaxUint32 - uint32(len(data)), Data: data}
	var first, second [8192]byte
	n, err := f.Encode(first[:], second[:])
	if err != nil || n != framed.MaxMessageSize {
		t.Fatalf("maximum fragment encoded %d bytes, %v", n, err)
	}
	wire := append(first[:], second[:]...)
	got, err := framed.Decode(wire)
	if err != nil || got.Offset != f.Offset || got.Total != f.Total || !bytes.Equal(got.Data, data) {
		t.Fatalf("maximum fragment decoded at %d of %d, %v", got.Offset, got.Total, err)
	}
	// At offset zero the extra byte fits the value but exceeds the message limit.
	clear(wire[37:41])
	if _, err := framed.Decode(append(wire, 0)); err != interest.ErrSequence {
		t.Fatalf("oversized message returned %v", err)
	}
}

func TestCodecAllocations(t *testing.T) {
	e := interest.Event{Kind: interest.Enter, Position: interest.Position{Generation: 1, Revision: 7},
		Key: 37, Observation: 11, Data: []byte("x")}
	for _, split := range []int{20, 41, 42} {
		allocs := testing.AllocsPerRun(100, func() {
			var wire [42]byte
			f, last, err := framed.Split(e, 0, len(wire))
			if err != nil || !last {
				t.Fatal("event did not fit the message")
			}
			n, err := f.Encode(wire[:split:split], wire[split:])
			if err != nil {
				t.Fatal(err)
			}
			got, err := framed.Decode(wire[:n])
			if err != nil || len(got.Data) != 1 || got.Data[0] != 'x' {
				t.Fatal("fragment did not round-trip")
			}
		})
		if allocs != 0 {
			t.Fatalf("split %d: %v allocations", split, allocs)
		}
	}
}

func TestInvalidFragment(t *testing.T) {
	// The peer varies one field of a legal message in each case.
	base := [41]byte{0: 1, 8: 1, 16: 7, 24: 37, 32: 11, 36: 1}
	leave := base
	leave[0], leave[36] = 3, 0
	checkpoint := [41]byte{0: 4, 8: 1, 16: 7}
	reset := [41]byte{0: 5, 8: 2}
	for _, tc := range []struct {
		name    string
		header  [41]byte
		at      int
		value   byte
		payload string
	}{
		{"unknown kind", base, 0, 6, "x"},
		{"zero generation", base, 8, 0, "x"},
		{"zero revision", base, 16, 0, "x"},
		{"zero key", base, 24, 0, "x"},
		{"zero observation", base, 32, 0, "x"},
		{"offset past total", base, 40, 2, "x"},
		{"data past total", base, 40, 1, "x"},
		{"empty fragment in nonempty value", base, 40, 0, ""},
		{"leave with total", leave, 36, 1, ""},
		{"leave with offset", leave, 40, 1, ""},
		{"leave with data", leave, 40, 0, "x"},
		{"named checkpoint", checkpoint, 24, 1, ""},
		{"reset with observation", reset, 32, 1, ""},
		{"reset with revision", reset, 16, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.header[tc.at] = tc.value
			if _, err := framed.Decode(append(tc.header[:], tc.payload...)); err != interest.ErrSequence {
				t.Fatalf("Decode returned %v", err)
			}
		})
	}
	for n := range len(checkpoint) {
		if _, err := framed.Decode(checkpoint[:n]); err != interest.ErrSequence {
			t.Fatalf("%d-byte checkpoint prefix returned %v", n, err)
		}
	}
}

func TestEncodeRejectionPreservesDestination(t *testing.T) {
	f := framed.Fragment{Kind: interest.Update, Position: interest.Position{Generation: 1, Revision: 7},
		Key: 37, Observation: 11, Total: math.MaxUint32}
	for _, tc := range []struct {
		offset uint32
		length int
		size   int
		want   error
	}{
		{0, 1, 41, io.ErrShortBuffer},
		{math.MaxUint32 - 1, 2, 43, interest.ErrSequence}, // offset plus length would wrap
		{0, framed.MaxMessageSize - framed.HeaderSize + 1, framed.MaxMessageSize + 1, interest.ErrSequence},
	} {
		f.Offset, f.Data = tc.offset, make([]byte, tc.length)
		dst := bytes.Repeat([]byte{0xdd}, tc.size)
		before := bytes.Clone(dst)
		if n, err := f.Encode(dst[:20], dst[20:]); n != 0 || err != tc.want || !bytes.Equal(dst, before) {
			t.Fatalf("size %d: wrote %d, err = %v, want %v and intact destination", tc.size, n, err, tc.want)
		}
	}
}
