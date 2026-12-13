// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"math"
	"slices"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
)

func TestSenderSpatialChain(t *testing.T) {
	w := newWorld(t, 1)
	var ids [8]locus.ID
	for i := range ids {
		ids[i] = insert(t, w, 0)
	}
	s := senderFor(t, w, 4)
	s.buckets = s.buckets[:1] // Every move must repair a single collision chain.
	order := slices.Clone(ids[:])
	for i, id := range ids {
		if err := s.move(id, locus.Enter, len(ids)); err != nil {
			t.Fatal(err)
		}
		if i == 3 && s.move(ids[4], locus.Enter, 4) != ErrLimit {
			t.Fatal("initial membership overflow")
		}
	}
	if s.move(ids[0], locus.Enter, len(ids)) != ErrSequence {
		t.Fatal("duplicate arrival")
	}
	for _, id := range []locus.ID{ids[3], ids[0], ids[7], ids[4], ids[2], ids[1], ids[6], ids[5]} {
		if s.move(id, locus.Exit, len(ids)) != nil || s.move(id, locus.Exit, len(ids)) != ErrSequence {
			t.Fatal("departure must consume one membership")
		}
		i := slices.Index(order, id)
		order[i] = order[len(order)-1]
		order = order[:len(order)-1]
		for j, x := range order {
			_, link := s.spatialLink(x)
			if s.inside[j].id != x || *link != j+1 {
				t.Fatal("chain lost a moved row", i, j)
			}
		}
	}
	if len(s.inside) != 0 || s.buckets[0].inside != 0 {
		t.Fatal("membership remains after the last departure")
	}
}

// Between spatial moves each old observation belongs to exactly one
// resident or to the set of entities that have yet to return.
func checkBindings(t *testing.T, s *Sender) {
	t.Helper()
	pending := make(map[locus.ID]int)
	for i, m := range s.prev {
		pending[m.id] = i + 1
	}
	for i, row := range s.inside {
		_, link := s.spatialLink(row.id)
		if *link != i+1 || -min(row.link, 0) != pending[row.id] {
			t.Fatal("incorrect resident binding", row)
		}
		delete(pending, row.id)
	}
	for i := range s.buckets {
		b := &s.buckets[i]
		for j := b.away; j != 0; j = s.prev[j-1].link {
			id := s.prev[j-1].id
			if pending[id] != j || s.bucket(id) != b {
				t.Fatal("incorrect away binding", j)
			}
			delete(pending, id)
		}
	}
	if len(pending) != 0 {
		t.Fatal("lost bindings", pending)
	}
}

func TestSenderBindingMoves(t *testing.T) {
	w := newWorld(t, 1)
	image := make(map[locus.ID]Value)
	var fresh [4]locus.ID
	for i := range fresh {
		image[insert(t, w, 0)] = Value{Key: uint64(i + 1)}
		fresh[i] = insert(t, w, 20)
	}
	w.publish(0, image)
	s := senderFor(t, w, len(image))
	s.buckets = s.buckets[:1]
	until(t, s, func(Offer) error { return nil }, func() bool { return s.last.Revision == 1 })
	move := func(id locus.ID, kind locus.Kind) {
		t.Helper()
		if err := s.move(id, kind, cap(s.inside)); err != nil {
			t.Fatal(err)
		}
		checkBindings(t, s)
	}
	// Both sets fit the completed bound. Their union fills every
	// temporary slot. Reclaim old bindings out of departure order.
	for _, id := range fresh {
		move(id, locus.Enter)
	}
	for _, m := range s.prev {
		move(m.id, locus.Exit)
	}
	for _, i := range [...]int{2, 0, 3, 1} {
		move(s.prev[i].id, locus.Enter)
	}
	for _, id := range fresh {
		move(id, locus.Exit)
	}
	if got := testing.AllocsPerRun(100, func() {
		id := s.prev[0].id
		if s.move(id, locus.Exit, cap(s.inside)) != nil || s.move(id, locus.Enter, cap(s.inside)) != nil {
			t.Fatal("failed round trip")
		}
	}); got != 0 {
		t.Fatal("exit and reentry allocations", got)
	}
	checkBindings(t, s)
}

func TestSenderReentryCut(t *testing.T) {
	w, ids := projectionSpace(t, 2)
	image := map[locus.ID]Value{ids[0]: {Key: 1}, ids[1]: {Key: 2}}
	s := senderFor(t, &w, 2)
	s.buckets = s.buckets[:1]
	r := receiverFor(t, 2, 0)
	apply := func(o Offer) error { return r.Apply(o.Event) }
	checkpoint := func(at locus.Version) {
		t.Helper()
		w.publish(at, image)
		until(t, s, apply, func() bool { return r.Position() == (Position{1, uint64(len(w.history))}) })
		checkBindings(t, s)
	}
	move := func(id locus.ID, x int32) locus.Version {
		t.Helper()
		point, _ := locus.Point(x, 0)
		at, err := w.space.Replace(id, point)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	checkpoint(0)
	a, b := lookup(t, r, 1, ""), lookup(t, r, 2, "")
	move(ids[0], 4)
	checkpoint(move(ids[0], 0))
	if lookup(t, r, 1, "") != a || lookup(t, r, 2, "") != b {
		t.Fatal("changed an observation between visible cuts")
	}
	move(ids[0], 4)
	checkpoint(move(ids[1], 4))
	if s.buckets[0] != (bucket{}) || len(s.prev) != 0 {
		t.Fatal("published absence retained old bindings")
	}
	move(ids[1], 0)
	checkpoint(move(ids[0], 0))
	if lookup(t, r, 1, "") <= max(a, b) || lookup(t, r, 2, "") <= max(a, b) {
		t.Fatal("carried an observation across an empty cut")
	}
}

// Compare every offer with a direct scan. Shift and replace the
// eligible set while the same IDs can leave and reenter between cuts.
func TestSenderProjectionOrder(t *testing.T) {
	w := newWorld(t, 1)
	byID := make(map[locus.ID]uint64)
	for i := range 8 {
		byID[insert(t, w, 0)] = math.MaxUint64 ^ (1 << i)
	}
	w.publish(0, nil)
	s := senderFor(t, w, 8)
	s.buckets = s.buckets[:1]
	r := receiverFor(t, 8, 1)
	apply := func(o Offer) error { return r.Apply(o.Event) }
	until(t, s, apply, func() bool { return r.Position().Revision == 1 })
	var order []locus.ID
	for _, row := range s.inside {
		order = append(order, row.id)
	}
	if len(order) != len(byID) {
		t.Fatal("incomplete baseline")
	}
	var serial uint64
	var prev []Offer
	far, _ := locus.Point(4, 0)
	near, _ := locus.Point(0, 0)
	// Drop, replace and restore the tail. Then replace a middle row,
	// leaving the last survivor at its original position.
	tail := [...]int{0x7f, 0xbf, 0xff, 0x7f, 0xef, 0xdf}
	for step := range 256 + len(tail) {
		mask, version := step, uint64(step/3)
		spatial := s.last.Spatial
		if step >= 256 {
			mask = tail[step-256]
		} else if step%5 == 4 {
			id := order[0]
			if _, err := w.space.Replace(id, far); err != nil {
				t.Fatal(err)
			}
			var err error
			spatial, err = w.space.Replace(id, near)
			if err != nil {
				t.Fatal(err)
			}
			order[0], order[7] = order[7], id
		}
		pos := Position{1, uint64(step + 2)}
		values := make(map[locus.ID]Value)
		var want, next []Offer
		for j, id := range order {
			if mask&(1<<j) != 0 {
				v := version
				if step >= 256 && j%2 == 0 {
					v = uint64(step)
				}
				values[id] = Value{Key: byID[id], Version: v, Data: []byte{byte(v)}}
			}
		}
		for _, old := range prev {
			if _, ok := values[old.Entity]; !ok {
				want = append(want, Offer{Event{Leave, pos, old.Key, old.Observation, nil}, old.Entity, spatial})
			}
		}
		for _, id := range order {
			if v, ok := values[id]; ok {
				o := Offer{Event{Enter, pos, v.Key, 0, v.Data}, id, spatial}
				for _, old := range prev {
					if old.Entity == id {
						o.Kind, o.Observation = Update, old.Observation
						if slices.Equal(old.Data, v.Data) {
							o.Kind = 0
						}
					}
				}
				if o.Kind == Enter {
					serial++
					o.Observation = serial
				}
				if o.Kind != 0 {
					want = append(want, o)
				}
				next = append(next, o)
			}
		}
		want = append(want, Offer{Event: Event{Kind: Checkpoint, Position: pos}, Spatial: spatial})
		// The common prefix depends on identities alone. Each offer
		// (including the marker) will also cost exactly one refusal.
		prefix, updates := 0, 0
		for prefix < min(len(prev), len(next)) && prev[prefix].Entity == next[prefix].Entity {
			if next[prefix].Kind == Update {
				updates++
			}
			prefix++
		}
		covered := spatial == s.last.Spatial
		visits := 2 + len(order) + (len(prev) - prefix) + updates + (len(next) - prefix) + len(want)
		w.publish(spatial, values)
		offers := 0
		steps := until(t, s, func(o Offer) error {
			if len(want) == 0 || o.Kind != want[0].Kind || o.Position != pos || o.Spatial != spatial ||
				o.Entity != want[0].Entity || o.Key != want[0].Key || o.Observation != want[0].Observation ||
				!slices.Equal(o.Data, want[0].Data) {
				t.Fatal("offer disagrees with direct projection", step, o, want)
			}
			offers++
			if offers%2 != 0 {
				return iox.ErrWouldBlock
			}
			want = want[1:]
			return apply(o)
		}, func() bool { return r.Position() == pos })
		if covered && steps != visits {
			t.Fatal("unexpected visits", step, steps, visits, prefix, updates)
		}
		if len(want) != 0 || s.serial != serial || w.pin != (Cut{}) {
			t.Fatal("unfinished projection", step, want)
		}
		checkBindings(t, s)
		for id, key := range byID {
			if _, visible := values[id]; !visible && *s.keyLink(key) != 0 {
				t.Fatal("stale reservation", step, key)
			}
		}
		for i, o := range next {
			if *s.keyLink(o.Key) != i+1 || s.prev[i].id != o.Entity || lookup(t, r, o.Key, string(o.Data)) != o.Observation {
				t.Fatal("incorrect published index", step, i)
			}
		}
		prev = next
	}
}

// Keep key 1 and insert 7 before the survivors. The old even and odd
// branches interleave. Key 4 leaves from inside the detached even branch.
func TestSenderPruneBranches(t *testing.T) {
	w, ids := projectionSpace(t, 8)
	w.publish(0, nil)
	s := senderFor(t, &w, len(ids))
	accept := func(Offer) error { return nil }
	until(t, s, accept, func() bool { return s.last.Revision == 1 })
	before, after := make(map[locus.ID]Value), make(map[locus.ID]Value)
	for i, key := range [...]uint64{1, 7, 2, 4, 3, 8, 12, 5} {
		id := s.inside[i].id
		if key != 7 {
			before[id] = Value{Key: key}
		}
		if key != 4 {
			after[id] = Value{Key: key}
		}
	}
	w.publish(s.last.Spatial, before)
	until(t, s, accept, func() bool { return s.last.Revision == 2 })
	w.publish(s.last.Spatial, after)
	until(t, s, accept, func() bool { return s.phase == project && s.cursor == len(ids) })
	// Only keys 2 and 3 start branches. The pending 7 is a negative
	// child of 3 and must never mark a previous row.
	for i, marked := range [...]bool{false, true, false, true, true, true} {
		m := &s.prev[i+1]
		if (m.link < 0) != marked {
			t.Fatal("wrong branch mark", m.key, m.link)
		}
		if m.key == 4 {
			prior := slices.Clone(s.prev)
			err := s.Step(func(o Offer) error {
				if o.Kind != Leave || o.Key != 4 {
					t.Fatal("unexpected departure", o)
				}
				return iox.ErrWouldBlock
			})
			if (err != nil && err != iox.ErrWouldBlock) || !slices.Equal(s.prev, prior) || s.cursor != i+1 {
				t.Fatal("refusal advanced pruning", err)
			}
		}
		if err := s.Step(accept); err != nil {
			t.Fatal(err)
		}
	}
	if s.prev[0].child != [2]int{} || s.prev[0].link < 0 {
		t.Fatal("incorrect retained root", s.prev[0])
	}
	until(t, s, accept, func() bool { return s.last.Revision == 3 })
	checkBindings(t, s)
	for i, want := range [...][2]int{{3, 2}, {7, 4}, {5, 0}, {}, {0, 6}, {}, {}} {
		if s.prev[i].child != want {
			t.Fatal("incorrect rebuilt children", s.prev[i].key, s.prev[i].child, want)
		}
	}
}

// A reset can interrupt any destructive pass, including the interval
// after the last value was accepted but before the marker was admitted.
func TestSenderAbandonRebuild(t *testing.T) {
	for _, stop := range []Kind{Leave, Update, Enter, Checkpoint} {
		w, ids := projectionSpace(t, 5)
		w.publish(0, nil)
		s := senderFor(t, &w, len(ids))
		r := receiverFor(t, 3, 2)
		apply := func(o Offer) error { return r.Apply(o.Event) }
		until(t, s, apply, func() bool { return r.Position().Revision == 1 })
		// Keep the root. Key 9 shares a branch with both departures,
		// while 4 reserves a new branch directly under the root.
		w.publish(s.last.Spatial, map[locus.ID]Value{
			s.inside[0].id: {Key: 8, Data: []byte("a")},
			s.inside[1].id: {Key: 1},
			s.inside[2].id: {Key: 5},
		})
		until(t, s, apply, func() bool { return r.Position().Revision == 2 })
		second := map[locus.ID]Value{
			s.inside[0].id: {Key: 8, Version: 1, Data: []byte("bc")},
			s.inside[3].id: {Key: 9},
			s.inside[4].id: {Key: 4},
		}
		far, _ := locus.Point(4, 0)
		spatial, err := w.space.Replace(s.prev[2].id, far)
		if err != nil {
			t.Fatal(err)
		}
		w.publish(spatial, second)
		visits := 0
		until(t, s, func(o Offer) error {
			if o.Kind == stop {
				visits++
				if stop == Update && visits == 1 {
					o.Data = o.Data[:1]
					if err := r.ApplyPart(o.Event, 0, 2); err != nil {
						t.Fatal(err)
					}
					return iox.ErrMore
				}
				if stop == Checkpoint || visits == 2 {
					if s.prefix != 1 || !s.diverged || w.pin == (Cut{}) {
						t.Fatal("lost pending rebuild", stop)
					}
					return ErrDenied
				}
			}
			return apply(o)
		}, func() bool { return s.phase == reset })
		if w.pin != (Cut{}) || r.Position() != (Position{1, 2}) {
			t.Fatal("reset did not release only the pending cut", stop)
		}
		lookup(t, r, 8, "a")
		for _, row := range s.next[:cap(s.next)] {
			if row.data != nil {
				t.Fatal("held a released payload", stop)
			}
		}
		until(t, s, apply, func() bool { return r.Position() == (Position{2, 3}) })
		checkBindings(t, s)
		for _, value := range second {
			lookup(t, r, value.Key, string(value.Data))
		}
		if len(s.prev) != 3 || s.serial != 3 || s.prefix != 0 || s.diverged || w.releases != 4 {
			t.Fatal("incorrect replacement baseline", stop)
		}
	}
}

// Conflicts are still sequencing errors after the last fresh observation.
// A surviving observation remains usable at that boundary.
func TestSenderFinalObservation(t *testing.T) {
	for _, key := range []uint64{0, 1, 2, 3} {
		w := newWorld(t, 1)
		for range 3 {
			insert(t, w, 0)
		}
		w.publish(0, nil)
		s := senderFor(t, w, 3)
		r := receiverFor(t, 3, 0)
		apply := func(o Offer) error { return r.Apply(o.Event) }
		until(t, s, apply, func() bool { return r.Position().Revision == 1 })
		a, b, c := s.inside[0].id, s.inside[1].id, s.inside[2].id
		w.publish(s.last.Spatial, map[locus.ID]Value{b: {Key: 1}})
		until(t, s, apply, func() bool { return r.Position().Revision == 2 })
		s.serial = math.MaxUint64 - 1
		values := map[locus.ID]Value{a: {Key: 2}, b: {Key: 1, Version: 1}}
		if key != 0 {
			values[c] = Value{Key: key}
		}
		w.publish(s.last.Spatial, values)
		var err error
		for range 32 {
			err = s.Step(apply)
			if err != nil || r.Position().Revision == 3 {
				break
			}
		}
		if key == 0 {
			if err != nil || lookup(t, r, 2, "") != math.MaxUint64 || lookup(t, r, 1, "") != 1 {
				t.Fatal("lost a surviving observation", err)
			}
			continue
		}
		want := ErrSequence
		if key == 3 {
			want = ErrLimit
		}
		if err != want || s.Step(apply) != want || w.pin != (Cut{}) || r.Position().Revision != 2 {
			t.Fatal("wrong conflict precedence", key, err)
		}
	}
}

// Keys share successively longer low-bit prefixes. The last lookup
// follows all 64 edges, first through old rows and then through arrivals.
func TestSenderNameDepth(t *testing.T) {
	w, ids := projectionSpace(t, 65)
	s := senderFor(t, &w, len(ids))
	r := receiverFor(t, 33, 0)
	apply := func(o Offer) error { return r.Apply(o.Event) }
	checkpoint := func() {
		t.Helper()
		until(t, s, apply, func() bool { return r.Position().Revision == uint64(len(w.history)) })
	}
	w.publish(0, nil)
	until(t, s, apply, func() bool { return s.phase == project })
	checkpoint()
	before, after := make(map[locus.ID]Value), make(map[locus.ID]Value)
	for i, row := range s.inside {
		v := Value{Key: math.MaxUint64 ^ (uint64(1) << i)}
		if i < 32 {
			before[row.id] = v
		} else {
			after[row.id] = v
		}
	}
	w.publish(s.last.Spatial, before)
	checkpoint()
	w.publish(s.last.Spatial, after)
	until(t, s, apply, func() bool { return s.phase == project && s.cursor == len(ids) })
	for i := range ids {
		key := math.MaxUint64 ^ (uint64(1) << i)
		want := i + 1
		if i >= 32 {
			want = -(i - 31)
		}
		if got := *s.keyLink(key); got != want {
			t.Fatal("wrong reservation", i, got, want)
		}
	}
	checkpoint()
	lookup(t, r, math.MaxUint64, "")
	// The first key was absent throughout cut three. A different
	// entity may now use it, with a new observation.
	v := before[s.inside[0].id]
	w.publish(s.last.Spatial, map[locus.ID]Value{s.inside[1].id: v})
	checkpoint()
	if lookup(t, r, v.Key, "") != 66 {
		t.Fatal("a released key retained its previous observation")
	}
}

type projectionReads struct {
	Source
	ids []locus.ID
}

func (s *projectionReads) Value(at Cut, id locus.ID) (Value, bool) {
	s.ids = append(s.ids, id)
	return s.Source.Value(at, id)
}

// Every subset of six visible rows changes in turn. Invisible members
// still need a value check, and a refused marker still owns the pin.
func TestSenderOrderedUpdates(t *testing.T) {
	w, ids := projectionSpace(t, 8)
	source := &projectionReads{Source: &w}
	s := senderFor(t, source, len(ids))
	r := receiverFor(t, 6, 2)
	apply := func(o Offer) error { return r.Apply(o.Event) }
	w.publish(0, nil)
	until(t, s, apply, func() bool { return r.Position().Revision == 1 })
	visible := s.inside[1:7]
	image := make(map[locus.ID]Value)
	for i, row := range visible {
		image[row.id] = Value{Key: uint64(10 + i), Data: []byte{0, 0}}
	}
	w.publish(s.last.Spatial, image)
	until(t, s, apply, func() bool { return r.Position().Revision == 2 })

	for mask := range 1 << len(visible) {
		var want []Offer
		pos := Position{1, uint64(mask + 3)}
		at := s.last.Spatial
		for i, row := range visible {
			if mask&(1<<i) != 0 {
				v := image[row.id]
				v.Version++
				v.Data = []byte{byte(i), byte(v.Version)}
				image[row.id] = v
				want = append(want, Offer{Event{Update, pos, v.Key, uint64(i + 1), v.Data}, row.id, at})
			}
		}
		want = append(want, Offer{Event: Event{Kind: Checkpoint, Position: pos}, Spatial: at})
		source.ids = source.ids[:0]
		w.publish(at, image)
		// Acquisition and one visit per spatial member precede the first offer.
		for range 1 + len(ids) {
			if err := s.Step(func(Offer) error { t.Fatal("early offer", mask); return nil }); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.EqualFunc(source.ids, s.inside, func(id locus.ID, m resident) bool { return id == m.id }) {
			t.Fatal("incomplete capture", mask, source.ids)
		}
		if len(s.next) != len(want)-1 {
			t.Fatal("scheduled an unchanged prefix row", mask, len(s.next))
		}
		for _, expected := range want {
			// Refuse once and consume every update in two parts.
			attempt := 0
			admit := func(o Offer) error {
				attempt++
				if o.Kind != expected.Kind || o.Entity != expected.Entity || o.Key != expected.Key ||
					o.Observation != expected.Observation || o.Position != pos || o.Spatial != at ||
					!slices.Equal(o.Data, expected.Data) || w.pin != (Cut{pos.Revision, at}) {
					t.Fatal(mask, attempt, o, expected, w.pin)
				}
				if attempt == 1 {
					return iox.ErrWouldBlock
				}
				if o.Kind == Checkpoint {
					return apply(o)
				}
				offset := attempt - 2
				o.Data = o.Data[offset : offset+1]
				if err := r.ApplyPart(o.Event, offset, 2); err != nil {
					return err
				}
				if offset == 0 {
					return iox.ErrMore
				}
				return nil
			}
			steps := 2
			if expected.Kind == Update {
				steps++
			}
			for i := range steps {
				err := s.Step(admit)
				if attempt != i+1 || (i == 0 && err != iox.ErrWouldBlock) || (i != 0 && err != nil) {
					t.Fatal("wrong offer schedule", mask, i, attempt, err)
				}
			}
		}
		if r.Position() != pos || w.pin != (Cut{}) || len(source.ids) != len(ids) {
			t.Fatal(mask, r.Position(), w.pin, source.ids)
		}
		for i, row := range visible {
			v := image[row.id]
			if lookup(t, r, v.Key, string(v.Data)) != uint64(i+1) {
				t.Fatal("replaced a survivor", mask, i)
			}
		}
	}
}
