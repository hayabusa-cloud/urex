// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"math"
	"slices"
	"testing"
)

func TestReceiverPartCopiesIntoUnpublishedRow(t *testing.T) {
	r := receiverFor(t, 1, 4)
	old, next := Position{1, 7}, Position{1, 8}
	apply := func(e Event) {
		t.Helper()
		if err := r.Apply(e); err != nil {
			t.Fatal(err)
		}
	}
	apply(Event{Enter, old, 1, 1, []byte("old")})
	apply(Event{Kind: Checkpoint, Position: old})
	_, held, _ := r.Lookup(1)
	apply(Event{Leave, next, 1, 1, nil})
	var scratch [2]byte
	e := Event{Enter, next, 2, 2, scratch[:]}
	for i, span := range [...]string{"ab", "cd"} {
		copy(scratch[:], span)
		if err := r.ApplyPart(e, i*len(scratch), 4); err != nil {
			t.Fatal(err)
		}
		clear(scratch[:])
		if _, _, visible := r.Lookup(2); visible || string(held) != "old" || r.Position() != old {
			t.Fatalf("after span %q: new key visible %t, prior borrow %q, position %v", span, visible, held, r.Position())
		}
	}
	apply(Event{Kind: Checkpoint, Position: next})
	if obs := lookup(t, r, 2, "abcd"); obs != 2 || r.Position() != next {
		t.Fatalf("published observation %d at %v", obs, r.Position())
	}
}

func TestReceiverPartBoundsAndIdentity(t *testing.T) {
	e := Event{Kind: Enter, Position: Position{1, 7}, Key: 9, Observation: 1, Data: []byte{1}}
	for _, tc := range []struct {
		name          string
		event         Event
		offset, total int
	}{
		{"negative offset", e, -1, 2}, {"negative total", e, 1, -1},
		{"past total", e, math.MaxInt, math.MaxInt}, {"repeat", e, 0, 2},
		{"different total", e, 1, 3}, {"empty past end", Event{Enter, e.Position, 9, 1, nil}, 2, 2},
		{"kind", Event{Update, e.Position, 9, 1, e.Data}, 1, 2},
		{"generation", Event{Enter, Position{2, 7}, 9, 1, e.Data}, 1, 2},
		{"revision", Event{Enter, Position{1, 8}, 9, 1, e.Data}, 1, 2},
		{"key", Event{Enter, e.Position, 8, 1, e.Data}, 1, 2},
		{"observation", Event{Enter, e.Position, 9, 2, e.Data}, 1, 2},
		{"checkpoint", Event{Kind: Checkpoint, Position: e.Position}, 0, 0},
		{"leave", Event{Leave, e.Position, 9, 1, nil}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := receiverFor(t, 1, 2)
			if err := r.ApplyPart(e, 0, 2); err != nil {
				t.Fatal(err)
			}
			if err := r.ApplyPart(tc.event, tc.offset, tc.total); err != ErrSequence {
				t.Fatalf("continuation returned %v", err)
			}
			if err := r.Apply(e); err != ErrClosed {
				t.Fatalf("receiver after rejection returned %v", err)
			}
		})
	}
}

func TestReceiverPartRequiresStart(t *testing.T) {
	r := receiverFor(t, 1, 2)
	e := Event{Kind: Enter, Position: Position{1, 7}, Key: 9, Observation: 1, Data: []byte{'x'}}
	if err := r.ApplyPart(e, 1, 2); err != ErrSequence {
		t.Fatalf("value starting at offset one returned %v", err)
	}
	if err := r.Apply(e); err != ErrClosed {
		t.Fatalf("receiver after rejection returned %v", err)
	}
}

func TestReceiverResetDuringPart(t *testing.T) {
	r := receiverFor(t, 1, 2)
	e := Event{Enter, Position{1, 7}, 9, 1, nil}
	if err := r.ApplyPart(e, 0, 2); err != nil {
		t.Fatal(err)
	}
	e.Data = []byte{'x'}
	if err := r.ApplyPart(e, 0, 2); err != nil {
		t.Fatal(err)
	}
	for _, event := range []Event{
		{Kind: Reset, Position: Position{2, 0}},
		{Enter, Position{2, 7}, 9, 1, []byte{'y'}},
		{Kind: Checkpoint, Position: Position{2, 7}},
	} {
		if err := r.Apply(event); err != nil {
			t.Fatal(err)
		}
	}
	lookup(t, r, 9, "y")
}

// All histories have identical published and staged rows, bytes, and high-water.
// Only the matching continuation, or the checkpoint of an idle history, succeeds.
func TestReceiverDistinguishesUnfinishedValues(t *testing.T) {
	const rows, size = 3, 4
	var zeros [size]byte
	pos := Position{1, 2}
	type choice struct {
		kind Kind
		key  uint64
		next int
	}
	choices := []choice{{}}
	for next := 1; next < size; next++ {
		choices = append(choices, choice{Enter, rows, next})
		for key := uint64(1); key <= rows; key++ {
			choices = append(choices, choice{Update, key, next})
		}
	}
	history := func(c choice) *Receiver {
		t.Helper()
		r := receiverFor(t, rows, size)
		if err := r.Apply(Event{Kind: Checkpoint, Position: Position{1, 1}}); err != nil {
			t.Fatal(err)
		}
		write := func(kind Kind, key uint64, n int) {
			t.Helper()
			e := Event{kind, pos, key, key, zeros[:1]}
			for offset := range n {
				if err := r.ApplyPart(e, offset, size); err != nil {
					t.Fatalf("%v on key %d at offset %d: %v", kind, key, offset, err)
				}
			}
		}
		for key := uint64(1); key <= rows; key++ {
			n := size
			if c.kind == Enter && c.key == key {
				n = c.next
			}
			write(Enter, key, n)
		}
		if c.kind == Update {
			write(Update, c.key, c.next)
		}
		return r
	}
	full := history(choice{})
	for _, prior := range choices {
		for _, probe := range choices {
			r := history(prior)
			if r.Position() != full.Position() || r.pendingRevision != full.pendingRevision || r.highest != full.highest ||
				r.published != full.published || r.staged != full.staged || r.free != full.free ||
				!slices.Equal(r.rows, full.rows) || !slices.Equal(r.storage, full.storage) {
				t.Fatalf("history %+v altered the common tables or cut", prior)
			}
			var err error
			if probe.kind == 0 {
				err = r.Apply(Event{Kind: Checkpoint, Position: pos})
			} else {
				e := Event{probe.kind, pos, probe.key, probe.key, zeros[:1]}
				err = r.ApplyPart(e, probe.next, size)
			}
			if prior == probe && err != nil || prior != probe && err != ErrSequence {
				t.Fatalf("history %+v, probe %+v: %v", prior, probe, err)
			}
		}
	}
}
