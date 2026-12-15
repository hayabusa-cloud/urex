// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"bytes"
	"testing"

	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

func TestSplitAdmission(t *testing.T) {
	event := interest.Event{
		Kind: interest.Update, Position: interest.Position{Generation: 2, Revision: 7},
		Key: 37, Observation: 11, Data: []byte("abcdefg-spare")[:7],
	}
	var offset uint32
	var received []byte
	for _, step := range []struct {
		room  int
		admit bool
		data  string
		last  bool
	}{
		{3, false, "abc", false},
		{3, true, "abc", false},
		{2, true, "de", false},
		{4, false, "fg", true},
		{2, true, "fg", true},
	} {
		f, last, err := framed.Split(event, offset, framed.HeaderSize+step.room)
		if err != nil || last != step.last || string(f.Data) != step.data {
			t.Fatalf("offset %d, room %d: got %q, last %t, err %v", offset, step.room, f.Data, last, err)
		}
		if f.Kind != event.Kind || f.Position != event.Position || f.Key != event.Key ||
			f.Observation != event.Observation || f.Total != 7 || f.Offset != offset {
			t.Fatalf("fragment at %d: %+v", offset, f)
		}
		if cap(f.Data) != len(f.Data) || &f.Data[0] != &event.Data[offset] {
			t.Fatalf("offset %d: fragment does not borrow exactly its byte range", offset)
		}
		if !step.admit {
			continue
		}
		var wire [framed.HeaderSize + 4]byte
		n, err := f.Encode(wire[:20], wire[20:])
		if err != nil {
			t.Fatal(err)
		}
		got, err := framed.Decode(wire[:n])
		if err != nil || int(got.Offset) != len(received) {
			t.Fatalf("peer fragment at %d: %+v, %v", len(received), got, err)
		}
		received = append(received, got.Data...)
		offset += uint32(len(f.Data))
	}
	if !bytes.Equal(received, event.Data) {
		t.Fatalf("peer received %q, want %q", received, event.Data)
	}
}

func TestSplitRejection(t *testing.T) {
	update := interest.Event{Kind: interest.Update, Position: interest.Position{Generation: 1, Revision: 7},
		Key: 37, Observation: 11, Data: []byte("x")}
	leave := update
	leave.Kind = interest.Leave
	empty := update
	empty.Data = nil
	for _, tc := range []struct {
		name   string
		event  interest.Event
		offset uint32
		limit  int
		want   error
	}{
		{"short header", empty, 0, framed.HeaderSize - 1, interest.ErrInvalid},
		{"over profile", update, 0, framed.MaxMessageSize + 1, interest.ErrInvalid},
		{"no payload room", update, 0, framed.HeaderSize, interest.ErrLimit},
		{"already complete", update, 1, framed.MaxMessageSize, interest.ErrSequence},
		{"past end", update, 2, framed.MaxMessageSize, interest.ErrSequence},
		{"empty offset", empty, 1, framed.HeaderSize, interest.ErrSequence},
		{"leave with data", leave, 0, framed.MaxMessageSize, interest.ErrSequence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, last, err := framed.Split(tc.event, tc.offset, tc.limit)
			if err != tc.want || last || got.Kind != 0 || got.Position != (interest.Position{}) ||
				got.Key != 0 || got.Observation != 0 || got.Total != 0 || got.Offset != 0 || got.Data != nil {
				t.Fatalf("Split returned %+v, %t, %v, want an empty result and %v", got, last, err, tc.want)
			}
		})
	}
}
