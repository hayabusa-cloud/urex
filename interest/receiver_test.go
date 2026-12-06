// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"math"
	"testing"
)

func TestReceiverPublishesWholeCut(t *testing.T) {
	r := receiverFor(t, 1, 3)
	apply := func(k Kind, rev, key, obs uint64, data []byte) {
		t.Helper()
		if err := r.Apply(Event{k, Position{1, rev}, key, obs, data}); err != nil {
			t.Fatal(err)
		}
	}
	scratch := []byte("old")
	apply(Enter, 7, 9, 1, scratch)
	copy(scratch, "new")
	apply(Checkpoint, 7, 0, 0, nil)
	_, held, ok := r.Lookup(9)
	if !ok || string(held) != "old" || cap(held) != len(held) {
		t.Fatalf("published borrow %q, present %t", held, ok)
	}
	apply(Leave, 8, 9, 1, nil)
	apply(Enter, 8, 5, 2, nil)
	apply(Update, 8, 5, 2, scratch)
	if string(held) != "old" || lookup(t, r, 9, "old") != 1 || r.Position().Revision != 7 {
		t.Fatal("staging reused published storage")
	}
	if _, _, ok := r.Lookup(5); ok {
		t.Fatal("unpublished replacement visible")
	}
	apply(Checkpoint, 8, 0, 0, nil)
	observation := lookup(t, r, 5, "new")
	if _, _, ok := r.Lookup(9); ok {
		t.Fatal("departed key still visible")
	}
	apply(Checkpoint, 9, 0, 0, nil)
	if got := r.Position(); got != (Position{1, 9}) {
		t.Fatalf("checkpoint without edits published position %v", got)
	}
	if got := lookup(t, r, 5, "new"); got != observation {
		t.Fatalf("checkpoint without edits changed observation from %d to %d", observation, got)
	}
}

func TestReceiverInvalidatesRejectedInput(t *testing.T) {
	pos := Position{1, 6}
	for _, tc := range []struct {
		name string
		bad  Event
		want error
	}{
		{"skipped revision", Event{Kind: Checkpoint, Position: Position{1, 7}}, ErrSequence},
		{"foreign generation", Event{Kind: Checkpoint, Position: Position{2, 6}}, ErrSequence},
		{"named checkpoint", Event{Kind: Checkpoint, Position: pos, Key: 1}, ErrSequence},
		{"reset revision", Event{Kind: Reset, Position: Position{2, 1}}, ErrSequence},
		{"reset generation", Event{Kind: Reset, Position: Position{1, 0}}, ErrSequence},
		{"missing observation", Event{Kind: Update, Position: pos, Key: 1}, ErrSequence},
		{"wrong observation", Event{Leave, pos, 1, 2, nil}, ErrSequence},
		{"leave with value", Event{Leave, pos, 1, 1, []byte("x")}, ErrSequence},
		{"repeated enter", Event{Enter, pos, 1, 2, nil}, ErrSequence},
		{"old observation", Event{Enter, pos, 2, 1, nil}, ErrSequence},
		{"unknown update", Event{Update, pos, 2, 2, nil}, ErrSequence},
		{"unknown kind", Event{Kind(99), pos, 1, 1, nil}, ErrSequence},
		{"slot bound", Event{Enter, pos, 2, 2, nil}, ErrLimit},
		{"value bound", Event{Update, pos, 1, 1, []byte("xy")}, ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := receiverFor(t, 1, 1)
			if err := r.Apply(Event{Enter, Position{1, 5}, 1, 1, nil}); err != nil {
				t.Fatal(err)
			}
			if err := r.Apply(Event{Kind: Checkpoint, Position: Position{1, 5}}); err != nil {
				t.Fatal(err)
			}
			if err := r.Apply(tc.bad); err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if _, _, ok := r.Lookup(1); ok || r.Position() != (Position{}) || r.Apply(tc.bad) != ErrClosed {
				t.Fatal("rejected sequence remained live")
			}
			if r.published != nil || r.staged != nil || r.storage != nil {
				t.Fatal("ended receiver retained its tables or payload storage")
			}
		})
	}
}

func TestReceiverResetRejectsOldCut(t *testing.T) {
	r := receiverFor(t, 1, 0)
	for _, e := range []Event{
		{Enter, Position{1, 10}, 1, 1, nil},
		{Kind: Reset, Position: Position{2, 0}},
		{Enter, Position{2, 9}, 1, 1, nil},
		{Kind: Checkpoint, Position: Position{2, 9}},
	} {
		if err := r.Apply(e); err != nil {
			t.Fatal(err)
		}
	}
	lookup(t, r, 1, "")
	if err := r.Apply(Event{Kind: Checkpoint, Position: Position{1, 10}}); err != ErrSequence {
		t.Fatalf("stale checkpoint returned %v", err)
	}
}

func TestReceiverRecoveryBaseline(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event Event
		want  error
	}{
		{"older checkpoint", Event{Kind: Checkpoint, Position: Position{4, 8}}, ErrSequence},
		{"older edit", Event{Enter, Position{4, 8}, 1, 1, nil}, ErrSequence},
		{"repeat published", Event{Kind: Checkpoint, Position: Position{4, 9}}, nil},
		{"advance past published", Event{Kind: Checkpoint, Position: Position{4, 11}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := receiverFor(t, 1, 0)
			for _, e := range []Event{
				{Kind: Checkpoint, Position: Position{1, 5}},
				{Kind: Reset, Position: Position{2, 0}},
				{Enter, Position{2, 9}, 1, 1, nil},
				{Kind: Checkpoint, Position: Position{2, 9}},
				{Kind: Reset, Position: Position{3, 0}},
				{Enter, Position{3, 12}, 2, 1, nil},
				{Kind: Reset, Position: Position{4, 0}},
			} {
				if err := r.Apply(e); err != nil {
					t.Fatal(err)
				}
			}
			if got := r.Position(); got != (Position{4, 0}) {
				t.Fatalf("after reset: position %v", got)
			}
			if err := r.Apply(tc.event); err != tc.want {
				t.Fatalf("Apply(%+v) = %v, want %v", tc.event, err, tc.want)
			}
			if tc.want != nil {
				return
			}
			if got := r.Position(); got != tc.event.Position {
				t.Fatalf("published %v, want %v", got, tc.event.Position)
			}
			for _, key := range []uint64{1, 2} {
				if _, _, ok := r.Lookup(key); ok {
					t.Fatalf("key %d from a prior generation is visible after recovery", key)
				}
			}
		})
	}
}

func TestStorageBounds(t *testing.T) {
	for _, params := range [][2]int{{0, 1}, {1, -1}, {math.MaxInt, 1}, {2, math.MaxInt}} {
		if _, err := NewReceiver(params[0], params[1]); err != ErrInvalid {
			t.Fatalf("receiver accepted %v", params)
		}
		if _, err := NewSender(&world{}, params[0], params[1]); err != ErrInvalid {
			t.Fatalf("sender accepted %v", params)
		}
	}
	if _, err := NewSender(nil, 1, 1); err != ErrInvalid {
		t.Fatal("accepted nil source")
	}
}
