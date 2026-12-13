// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import (
	"slices"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex/interest"
)

func allow(Disclosure[int]) error { return nil }

func attach(t testing.TB, w *World[int, int], key int, permit Permit[int]) *View[int, int] {
	t.Helper()
	region, _ := locus.Circle(0, 0, 2)
	v, err := w.Attach(uint64(key), key, region, permit)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func reach(t testing.TB, v *View[int, int], r uint64) {
	t.Helper()
	for range 256 + 4*len(v.source.world.entities) {
		if v.Position().Revision == r {
			return
		}
		if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	t.Fatal("checkpoint stalled", v.Position(), r)
}

func TestCoherentProjection(t *testing.T) {
	w := world(t, Config{2, 2, 2, 1})
	v := attach(t, w, 1, allow)
	reach(t, v, w.Revision())
	first, data, ok := v.Lookup(2)
	if !ok || data[0] != 2 {
		t.Fatal(first, data)
	}
	// The third actor enters the region and loses eligibility on the same turn.
	for _, a := range []Actor{actor(3, 0, false, 3), actor(2, 1, false, 2), actor(2, 1, true, 4), actor(2, 1, true, 5)} {
		if err := w.Update(a); err != nil {
			t.Fatal(err)
		}
		reach(t, v, w.Revision())
		if _, _, visible := v.Lookup(3); visible {
			t.Fatal("mixed revisions")
		}
		id, b, visible := v.Lookup(a.Key)
		if visible != a.Visible || visible && (b[0] != a.Data[0] || id == first) {
			t.Fatal(a, id, b)
		}
	}
}

func TestDepartureNamesPublishedValue(t *testing.T) {
	w := world(t, Config{1, 1, 1, 1})
	var edit Disclosure[int]
	hold := true
	v := attach(t, w, 1, func(d Disclosure[int]) error {
		if d.Kind == interest.Checkpoint {
			if d.Observation != 0 {
				t.Fatal("checkpoint named an observation", d)
			}
		} else if d.Key == 2 {
			edit = d
			if hold && d.Kind == interest.Leave {
				return iox.ErrWouldBlock
			}
		}
		return nil
	})
	reach(t, v, w.Revision())
	obs, _, ok := v.Lookup(2)
	want := Disclosure[int]{Observer: 1, Kind: interest.Enter, Position: v.Position(), Key: 2, Observation: obs, Member: 2, Version: 1}
	if !ok || obs == 0 || edit != want {
		t.Fatal(edit, want)
	}
	if err := w.Update(actor(2, 1, true, 8)); err != nil {
		t.Fatal(err)
	}
	reach(t, v, w.Revision())
	want.Kind, want.Position, want.Version = interest.Update, v.Position(), w.Revision()
	if edit != want {
		t.Fatal(edit, want)
	}

	// Hiding the actor also changes its value. Overwrite even that row
	// before retrying the removal of the last published value.
	if err := w.Update(actor(2, 1, false, 9)); err != nil {
		t.Fatal(err)
	}
	want.Kind, want.Position.Revision = interest.Leave, w.Revision()
	for range 64 {
		if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
		if edit.Kind == interest.Leave {
			break
		}
	}
	if id, data, ok := v.Lookup(2); edit != want || !ok || id != obs || len(data) != 1 || data[0] != 8 {
		t.Fatal(edit, want, id, data)
	}
	if err := w.Update(actor(2, 1, true, 10)); err != nil {
		t.Fatal(err)
	}
	edit, hold = Disclosure[int]{}, false
	reach(t, v, want.Position.Revision)
	if _, _, ok := v.Lookup(2); ok || edit != want || v.source.prior != (priorValue[int]{}) {
		t.Fatal(edit, want, ok, v.source.prior)
	}
}

// Only the first and last actors start within view. Keys run backwards
// so sorting by key would change the order of permission checks.
func sparseActors(n int) []Actor {
	actors := make([]Actor, n)
	for i := range actors {
		x := int32(i + 10)
		if i == 0 || i == n-1 {
			x = 0
		}
		actors[i] = actor(uint64(n-i), x, true, 1)
	}
	return actors
}

func TestSparseCheckpoints(t *testing.T) {
	const n = 4097
	actors := sparseActors(n)
	inside := actors[0].Shape
	w := seated(t, Config{1, 1, 1, 1}, actors)
	var got []uint64
	v := attach(t, w, n, func(d Disclosure[int]) error {
		if d.Kind == interest.Checkpoint {
			got = append(got, d.Key)
		}
		return nil
	})
	check := func() {
		t.Helper()
		reach(t, v, w.Revision())
		var want []uint64
		for _, a := range actors {
			if a.Shape == inside {
				want = append(want, a.Key)
			}
		}
		want = append(want, 0)
		if !slices.Equal(got, want) {
			t.Fatal(got, want)
		}
		got = got[:0]
	}
	check()
	// Cross both levels of word boundaries. Empty the view, then refill it.
	for _, i := range []int{4095, 64, 63, 65, 0, 64, 4095, 4096, 65, 63, 4096, 0} {
		x := int32(0)
		if actors[i].Shape == inside {
			x = int32(i + 10)
		}
		actors[i] = actor(actors[i].Key, x, true, 2)
		if err := w.Update(actors[i]); err != nil {
			t.Fatal(i, err)
		}
		check()
	}
}

func TestCheckpointOrder(t *testing.T) {
	// Actor 1 lives in the child of the root's first bit. Actor 2
	// lives in the next bit of the root, across the wrap.
	actors := []Actor{actor(1, 0, true, 1)}
	for key := uint64(3); key <= 65; key++ {
		actors = append(actors, actor(key, 10, true, 3))
	}
	actors = append(actors, actor(2, 1, true, 2))
	w := seated(t, Config{2, 1, 1, 1}, actors)
	var trace []uint64
	var answer [3]error
	resets := 0
	v := attach(t, w, 1, func(d Disclosure[int]) error {
		switch d.Kind {
		case interest.Checkpoint:
			trace = append(trace, d.Key)
			return answer[d.Key]
		case interest.Reset:
			resets++
			if resets == 1 {
				return iox.ErrWouldBlock
			}
		}
		return nil
	})
	reach(t, v, w.Revision())
	if err := w.Update(actor(1, 10, true, 4)); err != nil {
		t.Fatal(err)
	}
	reach(t, v, w.Revision())
	prev := v.Position()
	if err := w.Update(actor(1, 0, true, 5)); err != nil {
		t.Fatal(err)
	}
	// Actor 1 reenters after actor 2. Hold the marker, then revoke 2
	// while 1 waits. A cached grant or reversed order would reset early.
	attempt := func(want ...uint64) {
		t.Helper()
		trace = trace[:0]
		for range 64 {
			if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
				t.Fatal(err)
			}
			if len(trace) != 0 {
				break
			}
		}
		if !slices.Equal(trace, want) || v.Position() != prev || resets != 0 {
			t.Fatal(trace, want, v.Position(), resets)
		}
	}
	answer[0] = iox.ErrWouldBlock
	attempt(1, 2, 0)
	answer[1], answer[2] = iox.ErrWouldBlock, interest.ErrDenied
	attempt(1)
	answer[1] = nil
	attempt(1, 2)
	if err := v.Step(); err != iox.ErrWouldBlock || resets != 1 || v.Position() != prev {
		t.Fatal(err, resets, v.Position())
	}
	if err := w.Update(actor(2, 10, true, 6)); err != nil {
		t.Fatal(err)
	}
	trace, answer[0] = trace[:0], nil
	reach(t, v, w.Revision())
	if resets != 2 || v.Position().Generation != prev.Generation+1 || !slices.Equal(trace, []uint64{1, 0}) {
		t.Fatal(resets, v.Position(), trace)
	}
}

func TestCarriedRowGrant(t *testing.T) {
	w := world(t, Config{2, 1, 1, 1})
	deny, held := false, false
	v := attach(t, w, 1, func(d Disclosure[int]) error {
		if d.Kind == interest.Checkpoint && d.Key == 2 {
			if deny {
				return interest.ErrDenied
			}
			if held {
				return iox.ErrWouldBlock
			}
		}
		return nil
	})
	reach(t, v, w.Revision())
	prev := v.Position()
	held = true
	if err := w.Update(actor(1, 0, true, 7)); err != nil {
		t.Fatal(err)
	}
	for range 64 {
		if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	if _, b, _ := v.Lookup(1); v.Position() != prev || b[0] != 1 {
		t.Fatal("early publication")
	}
	deny = true
	for range 64 {
		if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
		if v.Position().Generation != prev.Generation {
			break
		}
	}
	if p := v.Position(); p.Revision != 0 || p.Generation != 2 {
		t.Fatal(p)
	}
	deny, held = false, false
	reach(t, v, w.Revision())
}

func TestReplayUsesEachSpatialFrontier(t *testing.T) {
	w := world(t, Config{3, 1, 1, 1})
	v := attach(t, w, 1, allow)
	start := w.Revision()
	reach(t, v, start)
	// Actor 3 enters, changes its payload in place and exits before the
	// next read. Applying the final geometry early would hide both values.
	for _, a := range []Actor{actor(3, 0, true, 7), actor(3, 0, true, 8), actor(3, 10, true, 9)} {
		if err := w.Update(a); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []byte{7, 8} {
		reach(t, v, start+uint64(i)+1)
		_, data, ok := v.Lookup(3)
		if !ok || len(data) != 1 || data[0] != want {
			t.Fatal(v.Position(), data, ok)
		}
	}
	reach(t, v, w.Revision())
	if _, _, ok := v.Lookup(3); ok || v.Position().Generation != 1 {
		t.Fatal(v.Position(), ok)
	}
}

func TestDelayedObservers(t *testing.T) {
	w := world(t, Config{2, 2, 2, 1})
	a, b := attach(t, w, 1, allow), attach(t, w, 2, allow)
	reach(t, a, w.Revision())
	reach(t, b, w.Revision())
	geometry := w.head.Spatial
	for i := range 5 {
		if err := w.Update(actor(1, 0, true, byte(i))); err != nil {
			t.Fatal(err)
		}
		reach(t, a, w.Revision())
		if w.head.Spatial != geometry {
			t.Fatal("stationary update changed geometry")
		}
		if i == 1 {
			reach(t, b, w.Revision())
			if b.Position().Generation != 1 {
				t.Fatal("gap at bound")
			}
		}
	}
	reach(t, b, w.Revision())
	if a.Position().Generation != 1 || b.Position().Generation != 2 {
		t.Fatal(a.Position(), b.Position())
	}
}

func TestPinnedSeatReplacedBeforeCheckpoint(t *testing.T) {
	w := world(t, Config{1, 2, 2, 1})
	a, b := attach(t, w, 1, allow), attach(t, w, 2, allow)
	for _, v := range []*View[int, int]{a, b} {
		if err := v.Step(); err != nil {
			t.Fatal(err)
		}
	}
	old := a.source.base + 1
	if a.source.cut.Revision != w.Revision() || b.source.cut.Revision != w.Revision() || a.source.base == b.source.base {
		t.Fatal(a.source.cut, b.source.cut)
	}
	leaving, err := w.Leave(2, 2)
	if err != nil || leaving != b {
		t.Fatal(err)
	}
	if err := w.Seat(2, 1, 9); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil || w.seats[old].member != 2 || w.seats[1].member != 9 {
		t.Fatal(err, w.seats[old], w.seats[1])
	}
	current := w.Revision()
	for range 128 {
		if err := a.Step(); err != nil && err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
		pos := a.Position()
		if pos.Revision != 0 && pos.Revision != current {
			t.Fatal("published a retired seat", pos)
		}
		if pos.Revision == current {
			if _, _, ok := a.Lookup(2); !ok || w.seats[old].member != 9 || pos.Generation != 2 {
				t.Fatal("new baseline", pos, w.seats[old])
			}
			return
		}
	}
	t.Fatal("no new baseline")
}

func TestEmptyAndPayloadOnlyCheckpoints(t *testing.T) {
	w := world(t, Config{1, 1, 1, 1})
	v := attach(t, w, 1, allow)
	reach(t, v, w.Revision())
	for _, a := range []Actor{actor(1, 0, false, 1), actor(2, 1, false, 2), actor(2, 1, false, 3), actor(2, 1, true, 4)} {
		if err := w.Update(a); err != nil {
			t.Fatal(err)
		}
		reach(t, v, w.Revision())
		if _, _, ok := v.Lookup(1); ok {
			t.Fatal("hidden self")
		}
		_, data, ok := v.Lookup(2)
		if a.Key == 2 && (ok != a.Visible || ok && (len(data) != 1 || data[0] != a.Data[0])) {
			t.Fatal(a, data)
		}
	}
}

func TestWatchPressureAndReattach(t *testing.T) {
	w := world(t, Config{1, 2, 1, 1})
	a, b := attach(t, w, 1, allow), attach(t, w, 2, allow)
	reach(t, a, w.Revision())
	if err := b.Step(); err != iox.ErrWouldBlock {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	reach(t, b, w.Revision())
	old := b.Position()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	c := attach(t, w, 2, allow)
	reach(t, c, w.Revision())
	if old != c.Position() || b == c || b.Step() != interest.ErrClosed {
		t.Fatal(old, c.Position())
	}
	retiring, err := w.Leave(2, 2)
	if err != nil || retiring != c || c.Step() != interest.ErrClosed {
		t.Fatal(err)
	}
	if _, _, ok := c.Lookup(2); ok {
		t.Fatal("retired view")
	}
	if err := w.Seat(2, 1, 9); err != nil {
		t.Fatal(err)
	}
	if err := retiring.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestResetRefusalEndsView(t *testing.T) {
	w := world(t, Config{1, 1, 1, 1})
	v := attach(t, w, 1, func(Disclosure[int]) error { return interest.ErrDenied })
	for range 64 {
		if err := v.Step(); err != nil {
			if err != interest.ErrDenied || v.Step() != interest.ErrClosed {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("denied reset stayed live")
}

func TestViewRegistration(t *testing.T) {
	w := world(t, Config{1, 1, 1, 1})
	first := attach(t, w, 1, allow)
	reach(t, first, w.Revision())
	stale := *first
	if _, _, ok := stale.Lookup(2); ok || stale.Position() != (interest.Position{}) || stale.Step() != interest.ErrClosed {
		t.Fatal("copy drove a live view")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next := attach(t, w, 1, allow)
	if err := stale.Close(); err != interest.ErrClosed {
		t.Fatal("copy returned the reused slot", err)
	}
	reach(t, next, w.Revision())
	if v, err := w.Leave(1, 1); err != nil || v != next || next.Step() != interest.ErrClosed {
		t.Fatal("departure missed the new registration", err)
	}
}
