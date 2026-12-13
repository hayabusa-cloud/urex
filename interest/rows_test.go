// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// Walk the staged image without using find or the revision selector.
// Every acquired row must occur once in either the tree or the free list.
type testRow struct {
	obs  uint64
	data string
}

func checkRows(t *testing.T, r *Receiver, want map[uint64]testRow) {
	t.Helper()
	seen := make([]bool, len(r.rows)+1)
	visit := func(i int) *entry {
		if i < 1 || i > len(r.rows) || seen[i] {
			t.Fatal("invalid or repeated link", i)
		}
		seen[i] = true
		return &r.rows[i-1].current
	}
	got := make(map[uint64]testRow)
	var walk func(int, uint64, uint64)
	walk = func(i int, mask, prefix uint64) {
		if i == 0 {
			return
		}
		e := visit(i)
		if _, dup := got[e.key]; dup || e.key == 0 || e.key&mask != prefix {
			t.Fatal("invalid key", e.key, mask, prefix)
		}
		got[e.key] = testRow{e.observation, string(r.bytes(i, e))}
		bit := mask + 1
		if bit == 0 && e.child != [2]int{} {
			t.Fatal("child beyond key width")
		}
		walk(e.child[0], mask|bit, prefix)
		walk(e.child[1], mask|bit, prefix|bit)
	}
	walk(r.staged, 0, 0)
	for i := r.free; i != 0; {
		i = visit(i).child[0]
	}
	if slices.Contains(seen[1:], false) || !maps.Equal(got, want) {
		t.Fatal("lost row or incorrect staging", got, want)
	}
}

func TestReceiverPrefixes(t *testing.T) {
	gen := rand.New(rand.NewPCG(11, 37))
	keys := [...]uint64{1, 2, 3, 4, 5, 6, 7, 8, 16, 32, 64, 128, math.MaxUint64}
	r := receiverFor(t, len(keys), 2)
	var obs, last uint64
	var published map[uint64]testRow
	loans := make(map[uint64][]byte)
	staged := make(map[uint64]testRow)
	pos := Position{1, 1}
	check := func() {
		t.Helper()
		for _, k := range keys {
			want, present := published[k]
			o, data, ok := r.Lookup(k)
			if ok != present || o != want.obs || string(data) != want.data ||
				len(data) != cap(data) || string(loans[k]) != want.data {
				t.Fatal("published image or loan changed", pos, k, want, o, data, loans[k])
			}
		}
	}
	for step := range 4096 {
		k := keys[gen.IntN(len(keys))]
		v, exists := staged[k]
		switch {
		case step%97 == 96:
			pos = Position{pos.Generation + 1, last}
			if err := r.Apply(Event{Kind: Reset, Position: Position{Generation: pos.Generation}}); err != nil {
				t.Fatal(err)
			}
			clear(staged)
			clear(published)
			clear(loans)
			obs = 0
		case step%17 == 16:
			if err := r.Apply(Event{Kind: Checkpoint, Position: pos}); err != nil {
				t.Fatal(err)
			}
			published, last = maps.Clone(staged), pos.Revision
			clear(loans)
			for key := range published {
				_, loans[key], _ = r.Lookup(key)
			}
			pos.Revision++
		case exists && gen.IntN(3) == 0:
			if err := r.Apply(Event{Leave, pos, k, v.obs, nil}); err != nil {
				t.Fatal(err)
			}
			delete(staged, k)
		default:
			op := Update
			if !exists {
				obs++
				op, v.obs = Enter, obs
			}
			data := []byte{byte(step), byte(step >> 8)}
			for off := range data {
				if err := r.ApplyPart(Event{op, pos, k, v.obs, data[off : off+1]}, off, len(data)); err != nil {
					t.Fatal(err)
				}
				check()
			}
			v.data = string(data)
			staged[k] = v
		}
		check()
		checkRows(t, r, staged)
	}
}

// One path uses all 64 bits. Delete each of its 65 residents in turn.
func TestReceiverPromotion(t *testing.T) {
	var path [65]uint64
	path[64] = math.MaxUint64
	for i := range 64 {
		path[i] = path[64] ^ (1 << i)
	}
	for j, key := range path {
		r := receiverFor(t, len(path), 1)
		want := make(map[uint64]testRow)
		for i, k := range path {
			e := Event{Enter, Position{1, 1}, k, uint64(i + 1), []byte("a")}
			if err := r.Apply(e); err != nil {
				t.Fatal(err)
			}
			want[k] = testRow{e.Observation, "a"}
		}
		if err := r.Apply(Event{Kind: Checkpoint, Position: Position{1, 1}}); err != nil {
			t.Fatal(err)
		}
		checkRows(t, r, want)
		pos := Position{1, 2}
		if err := r.Apply(Event{Leave, pos, key, uint64(j + 1), nil}); err != nil {
			t.Fatal(err)
		}
		delete(want, key)
		checkRows(t, r, want)
		// At most the hole, the leaf and their two parents can change.
		changed := 0
		for _, row := range r.rows {
			if row.revision == pos.Revision {
				changed++
			}
		}
		if changed > 4 {
			t.Fatal("too many changed rows", j, changed)
		}
		// Reuse the only free slot. The old root must still see the whole path.
		if err := r.Apply(Event{Enter, pos, 1, 66, []byte("b")}); err != nil {
			t.Fatal(err)
		}
		want[1] = testRow{66, "b"}
		checkRows(t, r, want)
		for i, k := range path {
			if lookup(t, r, k, "a") != uint64(i+1) {
				t.Fatal("lost old observation", j, i)
			}
		}
		before := slices.Clone(r.rows)
		if err := r.Apply(Event{Kind: Checkpoint, Position: pos}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(before, r.rows) {
			t.Fatal("checkpoint rewrote the index")
		}
		if _, _, ok := r.Lookup(key); ok {
			t.Fatal("removed key survived", j)
		}
		for k, row := range want {
			if lookup(t, r, k, row.data) != row.obs {
				t.Fatal("lost successor", j, k)
			}
		}
	}
}

func TestReceiverRepeatedRevision(t *testing.T) {
	r := receiverFor(t, 2, 1)
	old, final := Position{1, math.MaxUint64 - 1}, Position{1, math.MaxUint64}
	apply := func(e Event) {
		t.Helper()
		if err := r.Apply(e); err != nil {
			t.Fatal(e, err)
		}
	}
	apply(Event{Enter, old, 2, 1, []byte("a")})
	apply(Event{Kind: Checkpoint, Position: old})
	apply(Event{Enter, final, 4, 2, []byte("b")})
	apply(Event{Kind: Reset, Position: Position{2, 0}})
	old.Generation, final.Generation = 2, 2
	apply(Event{Enter, old, 6, 1, []byte("c")})
	apply(Event{Kind: Checkpoint, Position: old})
	if _, _, ok := r.Lookup(4); ok {
		t.Fatal("abandoned link survived")
	}
	_, loan, _ := r.Lookup(6)
	for _, value := range []string{"d", "e", "c"} {
		apply(Event{Update, final, 6, 1, []byte(value)})
		if lookup(t, r, 6, "c") != 1 || string(loan) != "c" {
			t.Fatal("changed old view", value)
		}
	}
	apply(Event{Kind: Checkpoint, Position: final})
	if r.Position() != final || lookup(t, r, 6, "c") != 1 {
		t.Fatal("final checkpoint", r.Position())
	}
}
