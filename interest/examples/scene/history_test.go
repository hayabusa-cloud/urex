// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import (
	"math"
	"slices"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex/interest"
)

func actor(key uint64, x int32, shown bool, b byte) Actor {
	point, _ := locus.Point(x, 0)
	return Actor{key, point, shown, []byte{b}}
}

func world(t testing.TB, c Config) *World[int, int] {
	t.Helper()
	return seated(t, c, []Actor{actor(1, 0, true, 1), actor(2, 1, true, 2), actor(3, 10, true, 3)})
}

func seated(t testing.TB, c Config, actors []Actor) *World[int, int] {
	t.Helper()
	w, err := New[int, int](c, actors)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range actors {
		if err := w.Seat(a.Key, 1, int(a.Key)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for i, v := range w.views {
			if v != nil {
				if err := v.Close(); err != nil {
					t.Fatal(i, err)
				}
			}
		}
		for i := range w.entities {
			if m := w.seats[i].member; m != 0 {
				if _, err := w.Leave(w.entities[i].key, m); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := w.Close(); err != nil || !w.Settled() {
			t.Fatal("unsettled", err)
		}
	})
	return w
}

// Give each older view a disjoint image. The oldest recent image and every
// subsequent change also need distinct payloads.
func TestHistoryBounds(t *testing.T) {
	for h := 1; h <= 3; h++ {
		for slots := 1; slots <= 3; slots++ {
			w := world(t, Config{h, slots, slots, 1})
			next := byte(4)
			update := func(i int) {
				if err := w.Update(Actor{w.entities[i].key, w.entities[i].shape, true, []byte{next}}); err != nil {
					t.Fatal(err)
				}
				next++
			}
			for i := range slots {
				v := attach(t, w, i+1, allow)
				if err := v.Step(); err != nil {
					t.Fatal(err)
				}
				for j := range w.entities {
					update(j)
				}
			}
			for range h - 1 {
				update(0)
			}
			want := len(w.entities)*(slots+1) + h - 1
			if len(w.values) != want || len(w.data) != want {
				t.Fatal(h, slots, len(w.values), len(w.data))
			}
			var seen [256]bool
			for i := range w.values {
				p := w.bytes(i)
				if len(p) != 1 || p[0] == 0 || seen[p[0]] {
					t.Fatal(h, slots, i, p)
				}
				seen[p[0]] = true
			}
		}
	}
}

func openSource(t testing.TB, w *World[int, int], key int) *source[int, int] {
	t.Helper()
	s := &attach(t, w, key, allow).source
	watch, cut, err := s.Open()
	if err != nil || cut.Revision != w.Revision() || cut.Spatial != watch.Version() {
		t.Fatal(cut, err)
	}
	t.Cleanup(func() {
		if err := watch.Cancel(); err != nil {
			t.Fatal(err)
		}
	})
	return s
}

func TestSeatReplayPreservesValues(t *testing.T) {
	const size = 1 << 16
	a := actor(2, 1, true, 2)
	w := seated(t, Config{4, 1, 1, size}, []Actor{actor(1, 0, true, 1), a})
	s := openSource(t, w, 1)
	t.Cleanup(func() { s.Release(s.cut) })
	next := func() {
		t.Helper()
		s.Release(s.cut)
		if _, err := s.Next(s.cut); err != nil {
			t.Fatal(err)
		}
	}

	// Move the value out of its initial cell before changing membership.
	a.Data = make([]byte, size)
	for i := range a.Data {
		a.Data[i] = byte(i)
	}
	if err := w.Update(a); err != nil {
		t.Fatal(err)
	}
	next()
	cell, version := w.entities[1].cell, w.Revision()
	if cell == 1 || !slices.Equal(w.bytes(s.base+1), a.Data) {
		t.Fatal("value was not displaced and replayed")
	}
	values, data := slices.Clone(w.values), slices.Clone(w.data)
	member := 2
	for range 3 {
		// Fill the ring with two changes of membership before catching up.
		start := member
		for range 2 {
			if v, err := w.Leave(2, member); err != nil || v != nil {
				t.Fatal(v, err)
			}
			member++
			if err := w.Seat(2, member, member); err != nil {
				t.Fatal(err)
			}
		}
		for m := start; m < member; m++ {
			next()
			if w.seats[s.base+1] != (seat[int, int]{}) || s.prior != (priorValue[int]{2, m, version}) {
				t.Fatal("departure", m, s.prior)
			}
			next()
			if got := w.seats[s.base+1]; got != (seat[int, int]{m + 1, m + 1}) || s.prior.member != 0 {
				t.Fatal("admission", m, got, s.prior)
			}
		}
		if w.entities[1].cell != cell || !slices.Equal(w.values, values) || !slices.Equal(w.data, data) {
			t.Fatal("seat changes disturbed value storage")
		}
	}
}

func TestHistoryMatchesSnapshots(t *testing.T) {
	type state struct {
		room, member int
		visible      bool
		version      uint64
		data         string
	}
	type image [3]state
	for h := 1; h <= 5; h++ {
		w := world(t, Config{h, 1, 1, 3})
		s := openSource(t, w, 1)
		cut := s.cut
		model := image{{1, 1, true, 1, "\x01"}, {1, 2, true, 1, "\x02"}, {1, 3, true, 1, "\x03"}}
		check := func(rev uint64, seats []seat[int, int], cells [3]int, want image) {
			t.Helper()
			for i, cell := range cells {
				r := w.values[cell]
				p := w.bytes(cell)
				got := state{seats[i].room, seats[i].member, r.visible, r.version, string(p)}
				if got != want[i] || len(p) != cap(p) {
					t.Fatal(h, rev, i, got, want[i])
				}
			}
		}
		view := [3]int{s.base, s.base + 1, s.base + 2}
		recent := make([]image, h)
		for range 12 {
			before := model
			for j := range recent {
				q := w.Revision() + 1
				switch q % 7 {
				case 5:
					if _, err := w.Leave(3, model[2].member); err != nil {
						t.Fatal(err)
					}
					model[2].room, model[2].member = 0, 0
				case 6:
					if err := w.Seat(3, 2, int(q)); err != nil {
						t.Fatal(err)
					}
					model[2].room, model[2].member = 2, int(q)
				default:
					i := [5]int{0, 0, 2, 1, 0}[q%7]
					p := []byte{byte(q), 2, 3}[:q%4]
					a := Actor{uint64(i + 1), w.entities[i].shape, q%2 == 0, p}
					if err := w.Update(a); err != nil {
						t.Fatal(err)
					}
					model[i].visible, model[i].version, model[i].data = a.Visible, q, string(p)
					clear(p)
				}
				recent[j] = model
			}
			// Reconstruct the entire window backwards without a reader.
			seats := [3]seat[int, int](w.seats[:3])
			cells := [3]int{w.entities[0].cell, w.entities[1].cell, w.entities[2].cell}
			// The head and the H-1 live backward links partition every
			// value cell outside the private image, even on seat edits.
			seen := make(map[int]bool)
			for _, cell := range cells {
				seen[cell] = true
			}
			for j := h - 1; j >= 0; j-- {
				q := cut.Revision + uint64(j) + 1
				check(q, seats[:], cells, recent[j])
				if j > 0 {
					c := w.recent[(q-2)%uint64(h)]
					seen[c.before] = true
					if c.after < 0 {
						seats[c.actor].toggle(c.occupied)
					} else {
						cells[c.actor] = c.before
					}
				}
			}
			for cell := range w.values {
				private := cell >= s.base && cell < s.base+len(view)
				if seen[cell] == private {
					t.Fatal("value partition", h, cut, cell, seen)
				}
			}
			// Replay the same window forwards from the untouched cursor.
			check(cut.Revision, w.seats[s.base:], view, before)
			for _, want := range recent {
				s.Release(cut)
				next, err := s.Next(cut)
				if err != nil || next.Revision != cut.Revision+1 || next.Spatial != cut.Spatial {
					t.Fatal(h, cut, next, err)
				}
				cut = next
				check(cut.Revision, w.seats[s.base:], view, want)
			}
		}
		s.Release(cut)
		if _, err := s.Next(cut); err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
		if _, err := s.Next(interest.Cut{}); err != interest.ErrSequence {
			t.Fatal(err)
		}
	}
}

func TestExpiredPinIsPrivate(t *testing.T) {
	w := world(t, Config{2, 2, 2, 1})
	a, b := openSource(t, w, 1), openSource(t, w, 2)
	cut := a.cut
	val, ok := a.Value(cut, w.entities[0].id)
	if !ok || len(val.Data) != 1 {
		t.Fatal(val, ok)
	}
	for i := range 8 {
		if err := w.Update(actor(1, 0, true, byte(i+2))); err != nil {
			t.Fatal(err)
		}
		b.Release(b.cut)
		next, err := b.Next(b.cut)
		if err != nil || next.Revision != w.Revision() || w.bytes(b.base)[0] != byte(i+2) {
			t.Fatal(i, next, err)
		}
		if val.Data[0] != 1 || a.cut != cut {
			t.Fatal("overwrote a pinned value", i)
		}
	}
	a.Release(cut)
	b.Release(b.cut)
	if _, err := a.Next(cut); err != interest.ErrGap {
		t.Fatal("expired successor", err)
	}
}

func TestUnrepresentableHistory(t *testing.T) {
	a := actor(1, 0, true, 1)
	a.Data = nil
	for _, c := range []Config{
		{History: 1, Views: math.MaxInt, Watches: 1},
		{History: 1, Views: math.MaxInt / 2, Watches: 1},
		{History: math.MaxInt - 1, Views: 1, Watches: 1},
		{History: 1, Views: 1, Watches: 1, Payload: math.MaxInt},
	} {
		if _, err := New[int, int](c, []Actor{a}); err != interest.ErrInvalid {
			t.Fatal(c, err)
		}
	}
}

func TestSeatRequiresReflexiveIdentity(t *testing.T) {
	w, err := New[float64, float64](Config{1, 1, 1, 1}, []Actor{actor(1, 0, true, 1)})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range [][2]float64{{math.NaN(), 1}, {1, math.NaN()}, {0, 1}, {1, 0}} {
		if err := w.Seat(1, id[0], id[1]); err != interest.ErrInvalid || !w.CanSeat(1) || w.Revision() != 1 {
			t.Fatal(id, err, w.Revision())
		}
	}
	if err := w.Seat(1, 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Leave(1, 1); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil || !w.Settled() {
		t.Fatal(err)
	}
}

func TestReserveDepartures(t *testing.T) {
	w := world(t, Config{1, 1, 1, 1})
	w.head.Revision = math.MaxUint64 - 3
	if err := w.Update(actor(2, 1, true, 3)); err != interest.ErrLimit {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := w.Leave(uint64(i), i); err != nil || w.CanSeat(uint64(i)) {
			t.Fatal(i, err)
		}
	}
	if w.Revision() != math.MaxUint64 {
		t.Fatal(w.Revision())
	}
}

func TestFailedMovePreservesImage(t *testing.T) {
	w := world(t, Config{2, 1, 1, 1})
	start := w.Revision()
	bad := actor(1, 1, false, 42)
	bad.Shape = locus.Shape{}
	if err := w.Update(bad); err != locus.ErrShape || w.Revision() != start || !w.values[w.entities[0].cell].visible || w.bytes(w.entities[0].cell)[0] != 1 {
		t.Fatal(err)
	}
	if err := w.Close(); err != iox.ErrWouldBlock {
		t.Fatal(err)
	}
	if _, err := w.Leave(1, 77); err == nil {
		t.Fatal("stale departure")
	}
}
