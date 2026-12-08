// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"bytes"
	"io"
	"math"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

func encodePart(t *testing.T, f framed.Fragment) []byte {
	t.Helper()
	wire := make([]byte, framed.HeaderSize+len(f.Data))
	if _, err := f.Encode(wire, nil); err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestFramedReceiverMatchesWholeEvents(t *testing.T) {
	old := interest.Position{Generation: 1, Revision: 7}
	next := interest.Position{Generation: 1, Revision: 8}
	events := []interest.Event{
		{Kind: interest.Enter, Position: old, Key: 1, Observation: 1, Data: []byte("old")},
		{Kind: interest.Checkpoint, Position: old},
		{Kind: interest.Leave, Position: next, Key: 1, Observation: 1},
		{Kind: interest.Enter, Position: next, Key: 2, Observation: 2, Data: []byte("pair")},
		{Kind: interest.Update, Position: next, Key: 2, Observation: 2, Data: []byte("new")},
		{Kind: interest.Checkpoint, Position: next},
		{Kind: interest.Update, Position: interest.Position{Generation: 1, Revision: 9}, Key: 2, Observation: 2},
		{Kind: interest.Checkpoint, Position: interest.Position{Generation: 1, Revision: 9}},
	}
	for body := 1; body <= 4; body++ {
		for split := 0; split <= framed.HeaderSize+body; split++ {
			r, err := framed.NewReceiver(1, 4)
			if err != nil {
				t.Fatal(err)
			}
			want, err := interest.NewReceiver(1, 4)
			if err != nil {
				t.Fatal(err)
			}
			var loan []byte
			check := func() {
				t.Helper()
				if r.Position() != want.Position() || loan != nil && string(loan) != "old" {
					t.Fatalf("body %d split %d: position %+v, loan %q", body, split, r.Position(), loan)
				}
				for _, key := range []uint64{1, 2} {
					o, b, ok := r.Lookup(key)
					wo, wb, wok := want.Lookup(key)
					if o != wo || ok != wok || !bytes.Equal(b, wb) || cap(b) != len(b) {
						t.Fatalf("body %d split %d: key %d at %+v gave %d %q %t", body, split, key, r.Position(), o, b, ok)
					}
				}
			}
			for _, e := range events {
				var offset uint32
				for {
					f, last, err := framed.Split(e, offset, framed.HeaderSize+body)
					if err != nil {
						t.Fatal(err)
					}
					wire := encodePart(t, f)
					n := min(split, len(wire))
					length := uint64(len(wire))
					for _, chunk := range []framer.Chunk{{Length: length, Begin: true, Data: wire[:n]}, {Length: length, Data: wire[n:]}} {
						if err := r.Consume(chunk); err != nil {
							t.Fatal(err)
						}
						clear(chunk.Data)
						check()
					}
					if last && e.Kind == interest.Checkpoint {
						loan = nil
					}
					if err := r.Consume(framer.Chunk{Length: length, End: true}); err != nil {
						t.Fatal(err)
					}
					if last {
						break
					}
					offset += uint32(len(f.Data))
				}
				if err := want.Apply(e); err != nil {
					t.Fatal(err)
				}
				if e.Kind == interest.Checkpoint && e.Position == old {
					_, loan, _ = r.Lookup(1)
				}
				check()
			}
			if err := r.Finish(); err != nil || r.Finish() != nil || r.Consume(framer.Chunk{}) != io.EOF {
				t.Fatalf("clean finish: %v", err)
			}
		}
	}
}

func TestFramedReceiverInterruptedValue(t *testing.T) {
	for _, name := range []string{"reset", "unfinished value", "unpublished value", "missing End", "wrong header", "over limit", "bad wire"} {
		t.Run(name, func(t *testing.T) {
			r, err := framed.NewReceiver(1, 3)
			if err != nil {
				t.Fatal(err)
			}
			send := func(f framed.Fragment) {
				t.Helper()
				w := encodePart(t, f)
				if err := r.Consume(framer.Chunk{Length: uint64(len(w)), Begin: true, End: true, Data: w}); err != nil {
					t.Fatal(err)
				}
			}
			p := interest.Position{Generation: 1, Revision: 7}
			f := framed.Fragment{Kind: interest.Enter, Position: p, Key: 1, Observation: 1, Total: 3, Data: []byte("old")}
			send(f)
			send(framed.Fragment{Kind: interest.Checkpoint, Position: p})
			_, loan, _ := r.Lookup(1)
			f.Kind, f.Revision, f.Data = interest.Update, 8, []byte("a")
			var want error
			switch name {
			case "reset":
				send(f)
				if string(loan) != "old" {
					t.Fatal("prefix changed the published bytes")
				}
				reset := encodePart(t, framed.Fragment{Kind: interest.Reset, Position: interest.Position{Generation: 2}})
				if err := r.Consume(framer.Chunk{Begin: true, Length: framed.HeaderSize, Data: reset}); err != nil {
					t.Fatal(err)
				}
				if r.Position() != p || string(loan) != "old" {
					t.Fatal("reset took effect before End")
				}
				if err := r.Consume(framer.Chunk{End: true, Length: framed.HeaderSize}); err != nil {
					t.Fatal(err)
				}
				if _, _, ok := r.Lookup(1); ok || r.Position() != (interest.Position{Generation: 2}) {
					t.Fatal("reset retained the old cut")
				}
				send(framed.Fragment{Kind: interest.Checkpoint, Position: interest.Position{Generation: 2, Revision: 7}})
			case "unfinished value":
				send(f)
				want = io.ErrUnexpectedEOF
			case "unpublished value":
				f.Total = 1
				send(f)
				if r.Position() != p || string(loan) != "old" {
					t.Fatal("complete edit became visible before its checkpoint")
				}
			case "missing End":
				f.Total = 1
				w := encodePart(t, f)
				if err := r.Consume(framer.Chunk{Length: uint64(len(w)), Begin: true, Data: w}); err != nil {
					t.Fatal(err)
				}
				want = io.ErrUnexpectedEOF
			case "wrong header", "over limit", "bad wire":
				want = interest.ErrSequence
				if name == "wrong header" {
					send(f)
					f.Offset = 2 // One byte arrived. The next byte must be at offset one.
				} else if name == "over limit" {
					f.Total = 4
					want = interest.ErrLimit
				}
				w := encodePart(t, f)
				if name == "bad wire" {
					w[0] = 0
				}
				if err := r.Consume(framer.Chunk{Length: uint64(len(w)), Begin: true, Data: w[:framed.HeaderSize]}); err != want {
					t.Fatalf("complete header returned %v, want %v", err, want)
				}
				if _, _, ok := r.Lookup(1); ok || r.Consume(framer.Chunk{}) != want {
					t.Fatal("error did not immediately end the binding")
				}
			}
			if err := r.Finish(); err != want || r.Finish() != want {
				t.Fatalf("finish returned %v, want %v", err, want)
			}
			if _, _, ok := r.Lookup(1); ok || r.Position() != (interest.Position{}) {
				t.Fatal("finished receiver retained its view")
			}
		})
	}
}

func TestFramedReceiverPreparedCutAllocations(t *testing.T) {
	r, err := framed.NewReceiver(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	var stream framer.Decoder
	var wire [1 + framed.HeaderSize + 1]byte
	send := func(f framed.Fragment) {
		n, err := f.Encode(wire[1:], nil)
		if err != nil {
			t.Fatal(err)
		}
		wire[0] = byte(n)
		for i := range n + 1 {
			consumed, chunk, err := stream.Decode(wire[i : i+1])
			if consumed != 1 || err != nil && err != framer.ErrMore {
				t.Fatalf("BinaryStream byte %d: consumed %d, err %v", i, consumed, err)
			}
			if err := r.Consume(chunk); err != nil {
				t.Fatal(err)
			}
		}
	}
	value := [2]byte{'a', 'b'}
	pos := interest.Position{Generation: 1}
	cut := func(kind interest.Kind) {
		pos.Revision++
		f := framed.Fragment{Kind: kind, Position: pos, Key: 1, Observation: 1, Total: 2, Data: value[:1]}
		send(f)
		f.Offset, f.Data = 1, value[1:]
		send(f)
		send(framed.Fragment{Kind: interest.Checkpoint, Position: pos})
		o, data, ok := r.Lookup(1)
		if !ok || o != 1 || string(data) != "ab" || r.Position() != pos {
			t.Fatal("checkpoint did not publish both value bytes")
		}
	}
	cut(interest.Enter)
	if n := testing.AllocsPerRun(100, func() { cut(interest.Update) }); n != 0 {
		t.Fatalf("prepared two-fragment update and checkpoint allocated %g times", n)
	}
	if err := stream.Finish(); err != nil {
		t.Fatal(err)
	}
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestFramedReceiverConfiguration(t *testing.T) {
	for _, bounds := range [][2]int{{0, 1}, {1, -1}, {1, math.MaxInt}} {
		if _, err := framed.NewReceiver(bounds[0], bounds[1]); err != interest.ErrInvalid {
			t.Fatalf("bounds %v: %v", bounds, err)
		}
	}
}
