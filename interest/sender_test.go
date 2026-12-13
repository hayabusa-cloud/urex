// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"fmt"
	"slices"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
)

type snapshot struct {
	Cut
	values map[locus.ID]Value
}

type world struct {
	space           *locus.Space
	region          locus.Shape
	base            uint64 // Revision immediately before history[0].
	history         []snapshot
	pin             Cut
	opens, releases int
}

func newWorld(t testing.TB, subscriptions int) *world {
	t.Helper()
	s, err := locus.New(locus.Config{Dimensions: 2, Entities: 8, Subscriptions: subscriptions, Snapshots: 1, Writers: 2})
	if err != nil {
		t.Fatal(err)
	}
	area, _ := locus.Rect(-2, -2, 2, 2)
	return &world{space: s, region: area}
}

func (w *world) publish(v locus.Version, values map[locus.ID]Value) {
	w.history = append(w.history, snapshot{Cut{w.base + uint64(len(w.history)) + 1, v}, values})
}
func (w *world) Open() (locus.Subscription, Cut, error) {
	if w.pin != (Cut{}) {
		panic("two simultaneously pinned cuts")
	}
	sub, err := w.space.Watch(w.region)
	if err != nil {
		return locus.Subscription{}, Cut{}, err
	}
	w.opens++
	w.pin = Cut{w.base + uint64(len(w.history)), sub.Version()}
	return sub, w.pin, nil
}
func (w *world) Next(after Cut) (Cut, error) {
	if w.pin != (Cut{}) {
		panic("advanced a pinned cut")
	}
	if after.Revision < w.base {
		return Cut{}, ErrGap
	}
	index := after.Revision - w.base
	if index == uint64(len(w.history)) {
		return Cut{}, iox.ErrWouldBlock
	}
	w.pin = w.history[index].Cut
	return w.pin, nil
}

func (w *world) Value(at Cut, id locus.ID) (Value, bool) {
	if w.pin != at {
		panic("unpinned read")
	}
	v, ok := w.history[at.Revision-w.base-1].values[id]
	return v, ok
}
func (w *world) Release(c Cut) {
	if c != w.pin || c.Revision == 0 {
		panic("unpaired release")
	}
	w.pin = Cut{}
	w.releases++
}

func lookup(t *testing.T, r *Receiver, key uint64, data string) uint64 {
	t.Helper()
	obs, got, ok := r.Lookup(key)
	if !ok || string(got) != data {
		t.Fatalf("key %d: %q, present %t; want %q", key, got, ok, data)
	}
	return obs
}
func insert(t testing.TB, w *world, x int32) locus.ID {
	t.Helper()
	shape, _ := locus.Point(x, 0)
	id, _, err := w.space.Insert(shape)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func senderFor(t testing.TB, source Source, entities int) *Sender {
	t.Helper()
	s, err := NewSender(source, entities, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	})
	return s
}

func receiverFor(t *testing.T, entities, size int) *Receiver {
	t.Helper()
	r, err := NewReceiver(entities, size)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func until(t *testing.T, sender *Sender, admit func(Offer) error, done func() bool) int {
	t.Helper()
	for steps := range 128 {
		if done() {
			return steps
		}
		if err := sender.Step(admit); err != nil && err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	t.Fatal("sender made no progress toward the expected event")
	return 0
}

type annotatedSource struct {
	*world
	openErr error
}

func (s *annotatedSource) Open() (locus.Subscription, Cut, error) {
	if s.openErr != nil {
		return locus.Subscription{}, Cut{}, s.openErr
	}
	return s.world.Open()
}

func (s *annotatedSource) Next(after Cut) (Cut, error) {
	cut, err := s.world.Next(after)
	if err != nil {
		return cut, fmt.Errorf("next cut: %w", err)
	}
	return cut, nil
}

func TestSenderRetriesAnnotatedSource(t *testing.T) {
	w := newWorld(t, 1)
	id := insert(t, w, 0)
	values := map[locus.ID]Value{id: {Key: 7}}
	w.publish(0, values)
	source := &annotatedSource{world: w, openErr: fmt.Errorf("open: %w", iox.ErrWouldBlock)}
	s := senderFor(t, source, 1)
	r := receiverFor(t, 1, 0)
	apply := func(o Offer) error { return r.Apply(o.Event) }
	if err := s.Step(apply); err != iox.ErrWouldBlock || w.pin != (Cut{}) {
		t.Fatalf("blocked open: err %v, pin %+v", err, w.pin)
	}
	source.openErr = nil
	until(t, s, apply, func() bool { return r.Position().Revision == 1 })
	if err := s.Step(apply); err != iox.ErrWouldBlock || w.pin != (Cut{}) {
		t.Fatalf("caught up: err %v, pin %+v", err, w.pin)
	}

	far, _ := locus.Point(20, 0)
	exit, err := w.space.Replace(id, far)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Step(apply); err != nil || s.through != exit {
		t.Fatalf("reading ahead while the source is blocked: err %v, frontier %d, want %d", err, s.through, exit)
	}
	w.publish(exit, values)
	until(t, s, apply, func() bool { return r.Position().Revision == 2 })
	if _, _, ok := r.Lookup(7); ok || w.pin != (Cut{}) || w.releases != 2 {
		t.Fatalf("after departure: visible %t, pin %+v, releases %d", ok, w.pin, w.releases)
	}
}

func TestSenderPartialAdmissionRetainsOffer(t *testing.T) {
	w := newWorld(t, 1)
	id := insert(t, w, 0)
	w.publish(0, map[locus.ID]Value{id: {Key: 7, Data: []byte("abc")}})
	s := senderFor(t, w, 1)
	parts := 0
	admit := func(o Offer) error {
		if o.Kind != Enter || o.Entity != id || o.Position != (Position{1, 1}) ||
			o.Key != 7 || o.Observation != 1 || string(o.Data) != "abc" {
			t.Fatalf("unexpected offer on visit %d: %+v", parts, o)
		}
		parts++
		return fmt.Errorf("partial event: %w", iox.ErrMore)
	}
	until(t, s, admit, func() bool { return parts == 1 })
	pin, through := w.pin, s.through
	far, _ := locus.Point(10, 0)
	exit, err := w.space.Replace(id, far)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Step(admit); err != nil || parts != 2 || w.pin != pin || w.releases != 0 || s.through != through || s.count != 0 {
		t.Fatalf("partial acceptance: %v, offers %d, pin %+v, frontier %d, buffered %d", err, parts, w.pin, s.through, s.count)
	}
	refused := fmt.Errorf("sink full: %w", iox.ErrWouldBlock)
	if err := s.Step(func(Offer) error { return refused }); err != nil || s.through != exit || s.count != 1 || w.pin != pin {
		t.Fatalf("refusal before exit: %v, frontier %d, buffered %d, pin %+v", err, s.through, s.count, w.pin)
	}
	r := receiverFor(t, 1, 3)
	deliver := func(o Offer) error { return r.Apply(o.Event) }
	until(t, s, deliver, func() bool { return r.Position().Revision == 1 })
	if obs := lookup(t, r, 7, "abc"); obs != 1 || w.releases != 1 || w.pin != (Cut{}) {
		t.Fatalf("completed checkpoint: observation %d, releases %d, pin %+v", obs, w.releases, w.pin)
	}
}

type baseline struct {
	*world
	watch locus.Subscription
}

func (b *baseline) Open() (locus.Subscription, Cut, error) {
	if b.watch.Version() == 0 {
		return b.world.Open()
	}
	watch := b.watch
	b.watch = locus.Subscription{}
	b.pin = b.history[0].Cut
	return watch, b.pin, nil
}

func TestRegistrationFrontier(t *testing.T) {
	for _, older := range []bool{false, true} {
		w := newWorld(t, 1)
		id := insert(t, w, 0)
		sub, err := w.space.Watch(w.region)
		if err != nil {
			t.Fatal(err)
		}
		v := sub.Version() - 1
		if older {
			v--
		}
		w.publish(v, map[locus.ID]Value{id: {Key: 1, Data: []byte("x")}})
		s := senderFor(t, &baseline{w, sub}, 1)
		r := receiverFor(t, 1, 1)
		apply := func(o Offer) error { return r.Apply(o.Event) }
		if older {
			if err := s.Step(apply); err != ErrSequence || w.releases != 1 {
				t.Fatalf("stale baseline: err %v, releases %d", err, w.releases)
			}
		} else {
			until(t, s, apply, func() bool { return r.Position().Revision == 1 })
			lookup(t, r, 1, "x")
			// A later version may already be buffered when an earlier, silent
			// spatial cut is projected. Its departure belongs to the later cut.
			near, _ := locus.Point(1, 0)
			silent, err := w.space.Replace(id, near)
			if err != nil {
				t.Fatal(err)
			}
			far, _ := locus.Point(20, 0)
			exit, err := w.space.Replace(id, far)
			if err != nil {
				t.Fatal(err)
			}
			w.publish(silent, w.history[0].values)
			w.publish(exit, w.history[0].values)
			until(t, s, apply, func() bool { return r.Position().Revision == 2 })
			lookup(t, r, 1, "x")
			until(t, s, apply, func() bool { return r.Position().Revision == 3 })
			if _, _, ok := r.Lookup(1); ok {
				t.Fatal("missed the buffered departure")
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		again, err := w.space.Watch(w.region)
		if err != nil {
			t.Fatalf("watch slot still held: %v", err)
		}
		if err := again.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCloseReleasesPinnedCut(t *testing.T) {
	w := newWorld(t, 1)
	w.publish(0, nil)
	s := senderFor(t, w, 1)
	admit := func(Offer) error { return iox.ErrWouldBlock }
	until(t, s, admit, func() bool { return w.pin != (Cut{}) })
	for range 2 {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if w.pin != (Cut{}) || w.releases != 1 || s.Step(admit) != ErrClosed {
			t.Fatalf("after close: pin %v, releases %d", w.pin, w.releases)
		}
	}
	if s.source != nil || s.rows != nil || s.buckets != nil || s.inside != nil || s.prev != nil || s.next != nil {
		t.Fatal("closed sender retained its source or projection storage")
	}
}

func TestFinalWatchBatch(t *testing.T) {
	for _, path := range []string{"drain", "reset"} {
		t.Run(path, func(t *testing.T) {
			w := newWorld(t, 1)
			resident, arrival := insert(t, w, 0), insert(t, w, 20)
			values := map[locus.ID]Value{resident: {Key: 1}, arrival: {Key: 2, Data: []byte("a")}}
			watch, err := w.space.Watch(w.region)
			if err != nil {
				t.Fatal(err)
			}
			w.publish(watch.Version(), values)
			near, _ := locus.Point(1, 0)
			frontier, err := w.space.Replace(arrival, near)
			if err != nil {
				t.Fatal(err)
			}
			closed, err := watch.Close()
			if err != nil {
				t.Fatal(err)
			}

			s := senderFor(t, &baseline{w, watch}, 2)
			r := receiverFor(t, 2, 1)
			apply := func(o Offer) error { return r.Apply(o.Event) }
			until(t, s, apply, func() bool { return r.Position() == (Position{1, 1}) })
			// No successor is available yet. Read the arrival and close together.
			if err := s.Step(apply); err != nil {
				t.Fatal(err)
			}
			if s.watch != (locus.Subscription{}) {
				t.Error("sender retained the watch after its final read")
			}
			if _, _, ok := r.Lookup(2); ok {
				t.Fatal("read-ahead published the arrival")
			}
			if err := s.Step(apply); err != iox.ErrWouldBlock {
				t.Fatalf("waiting for the next source cut after watch closure: %v", err)
			}

			w.publish(frontier, values)
			generation := uint64(1)
			if path == "reset" {
				s.Reset()
				generation++
			}
			until(t, s, apply, func() bool { return r.Position() == (Position{generation, 2}) })
			obs := lookup(t, r, 2, "a")
			w.publish(s.last.Spatial, map[locus.ID]Value{resident: {Key: 1}, arrival: {Key: 2, Version: 1, Data: []byte("b")}})
			until(t, s, apply, func() bool { return r.Position() == (Position{generation, 3}) })
			if lookup(t, r, 2, "b") != obs {
				t.Fatal("payload-only update changed the observation")
			}
			if path == "drain" {
				w.publish(closed, nil)
				until(t, s, apply, func() bool { return w.pin.Revision == 4 })
				if err := s.Step(apply); err != locus.ErrClosed || w.pin != (Cut{}) {
					t.Fatalf("cut beyond the final watch version: err %v, pin %v", err, w.pin)
				}
			}
		})
	}
}

func TestLateBaselineWaitsForGeometry(t *testing.T) {
	w := newWorld(t, 1)
	inside := insert(t, w, 0)
	sub, err := w.space.Watch(w.region)
	if err != nil {
		t.Fatal(err)
	}
	far, _ := locus.Point(20, 0)
	version, err := w.space.Replace(inside, far)
	if err != nil {
		t.Fatal(err)
	}
	w.publish(version, map[locus.ID]Value{inside: {Key: 7, Data: []byte("hidden")}})
	s := senderFor(t, &baseline{w, sub}, 1)
	r := receiverFor(t, 1, 8)
	admit := func(o Offer) error {
		if o.Kind != Checkpoint || o.Spatial != version {
			t.Fatalf("baseline used the registration membership: %+v", o)
		}
		return r.Apply(o.Event)
	}
	until(t, s, admit, func() bool { return r.Position().Revision == 1 })
	if err := s.Step(admit); err != iox.ErrWouldBlock {
		t.Fatalf("caught-up sender returned %v", err)
	}
	// A successful Next pins even an invalid successor. Rejection releases it.
	w.publish(version, nil)
	w.history[1].Revision++
	if err := s.Step(admit); err != ErrSequence || w.releases != 2 || w.pin != (Cut{}) {
		t.Fatalf("invalid successor: error %v, pin %v, releases %d", err, w.pin, w.releases)
	}
}

func TestEmptySuccessorCheckpoint(t *testing.T) {
	w := newWorld(t, 1)
	w.publish(0, nil)
	s := senderFor(t, w, 1)
	r := receiverFor(t, 1, 1)
	apply := func(o Offer) error { return r.Apply(o.Event) }
	until(t, s, apply, func() bool { return r.Position() == (Position{1, 1}) })

	w.publish(s.last.Spatial, nil)
	if err := s.Step(apply); err != nil || w.pin.Revision != 2 || r.Position().Revision != 1 {
		t.Fatalf("acquiring empty successor: error %v, pin %+v, position %+v", err, w.pin, r.Position())
	}
	var attempts int
	err := s.Step(func(o Offer) error {
		attempts++
		if o.Kind != Checkpoint || o.Position != (Position{1, 2}) {
			t.Fatalf("unexpected offer %+v", o)
		}
		return iox.ErrWouldBlock
	})
	if err != iox.ErrWouldBlock || attempts != 1 || w.pin.Revision != 2 || w.releases != 1 {
		t.Fatalf("refused marker: error %v, attempts %d, pin %+v, releases %d", err, attempts, w.pin, w.releases)
	}
	if err := s.Step(apply); err != nil || r.Position() != (Position{1, 2}) || w.pin != (Cut{}) || w.releases != 2 {
		t.Fatalf("accepted marker: error %v, position %+v, pin %+v, releases %d", err, r.Position(), w.pin, w.releases)
	}
}

func TestProjectionAndAdmission(t *testing.T) {
	w := newWorld(t, 1)
	id := insert(t, w, 0)
	val := func(ver uint64, data string) map[locus.ID]Value {
		return map[locus.ID]Value{id: {Key: 7, Version: ver, Data: []byte(data)}}
	}
	w.publish(0, val(1, "first"))
	s := senderFor(t, w, 1)
	r := receiverFor(t, 1, 16)
	var seq []Kind
	var attempts, checkpoints int
	admit := func(o Offer) error {
		if o.Spatial != w.pin.Spatial {
			t.Fatalf("offered spatial version %d from pin %v", o.Spatial, w.pin)
		}
		if o.Revision == 1 {
			if pos := r.Position(); pos != (Position{1, 0}) || w.releases != 0 {
				t.Fatalf("published or released before acceptance: position %v, releases %d", pos, w.releases)
			}
			if _, _, ok := r.Lookup(7); ok {
				t.Fatal("value visible before its checkpoint")
			}
			switch o.Kind {
			case Enter:
				attempts++
				if o.Entity != id || o.Key != 7 || o.Observation != 1 || string(o.Data) != "first" {
					t.Fatalf("unexpected enter offer %+v", o)
				}
				if attempts == 1 {
					// Advance world state independently while the baseline is pinned.
					w.publish(w.pin.Spatial, val(2, "second"))
					return iox.ErrWouldBlock
				}
			case Checkpoint:
				checkpoints++
				if checkpoints == 1 {
					return iox.ErrWouldBlock
				}
			}
		}
		seq = append(seq, o.Kind)
		return r.Apply(o.Event)
	}
	publish := func(rev uint64) {
		until(t, s, admit, func() bool { return r.Position() == (Position{1, rev}) })
	}
	publish(1)
	first := lookup(t, r, 7, "first")
	publish(2)
	if obs := lookup(t, r, 7, "second"); obs != first {
		t.Fatalf("update changed observation from %d to %d", first, obs)
	}
	spatial := w.history[1].Spatial
	w.publish(spatial, nil)
	w.publish(spatial, val(2, "second"))
	publish(3)
	if _, _, ok := r.Lookup(7); ok {
		t.Fatal("ineligible stationary entity remained visible")
	}
	publish(4)
	if obs := lookup(t, r, 7, "second"); obs <= first {
		t.Fatalf("reentry reused observation %d", obs)
	}
	w.publish(spatial, val(2, "second"))
	publish(5)
	outside, _ := locus.Point(30, 0)
	moved, err := w.space.Replace(id, outside)
	if err != nil {
		t.Fatal(err)
	}
	w.publish(moved, val(3, "outside"))
	publish(6)
	want := []Kind{Enter, Checkpoint, Update, Checkpoint, Leave, Checkpoint, Enter, Checkpoint, Checkpoint, Leave, Checkpoint}
	if !slices.Equal(seq, want) || attempts != 2 || checkpoints != 2 || w.releases != 6 || w.pin != (Cut{}) {
		t.Fatalf("events %v, attempts %d/%d, releases %d, pin %v", seq, attempts, checkpoints, w.releases, w.pin)
	}
}

func TestMixedProjectionUnderRefusal(t *testing.T) {
	w := newWorld(t, 1)
	leave, keep := insert(t, w, 0), insert(t, w, 1)
	update, enter := insert(t, w, -1), insert(t, w, 2)
	storage := []byte("payload")
	before := map[locus.ID]Value{
		leave: {Key: 1}, keep: {Key: 2}, update: {Key: 3, Version: 1, Data: storage[:3]},
	}
	w.publish(0, before)
	s := senderFor(t, w, 4)
	r := receiverFor(t, 3, len(storage))
	apply := func(o Offer) error { return r.Apply(o.Event) }
	until(t, s, apply, func() bool { return r.Position().Revision == 1 })
	departed, retained, changed := lookup(t, r, 1, ""), lookup(t, r, 2, ""), lookup(t, r, 3, "pay")
	w.publish(s.last.Spatial, map[locus.ID]Value{
		keep: before[keep], update: {Key: 3, Version: 2, Data: storage[:3]}, enter: {Key: 4, Data: storage[:0]},
	})

	var pending Offer
	var admitted []Kind
	until(t, s, func(o Offer) error {
		if cap(o.Data) != len(o.Data) {
			t.Fatalf("%v offered length %d with capacity %d", o.Kind, len(o.Data), cap(o.Data))
		}
		switch o.Kind {
		case Leave:
			if o.Key != 1 || o.Observation != departed {
				t.Fatalf("unexpected departure %+v", o)
			}
		case Update:
			if o.Key != 3 || o.Observation != changed || len(o.Data) != 3 || &o.Data[0] != &storage[0] {
				t.Fatalf("version change failed to offer the borrowed value: %+v", o)
			}
		case Enter:
			if o.Key != 4 || o.Observation <= max(departed, retained, changed) || len(o.Data) != 0 {
				t.Fatalf("unexpected entry %+v", o)
			}
		}
		if pending.Kind == 0 {
			pending = o
			pending.Data = slices.Clone(o.Data)
			return iox.ErrWouldBlock
		}
		if pending.Kind != o.Kind || pending.Position != o.Position || pending.Key != o.Key ||
			pending.Observation != o.Observation || pending.Entity != o.Entity || pending.Spatial != o.Spatial ||
			!slices.Equal(pending.Data, o.Data) {
			t.Fatalf("retry changed the offer: first %+v, then %+v", pending, o)
		}
		pending = Offer{}
		admitted = append(admitted, o.Kind)
		return apply(o)
	}, func() bool { return r.Position().Revision == 2 })
	if len(admitted) != 4 || admitted[0] != Leave || admitted[3] != Checkpoint ||
		!slices.Contains(admitted, Update) || !slices.Contains(admitted, Enter) {
		t.Fatalf("admitted edits %v", admitted)
	}
	if _, _, ok := r.Lookup(1); ok || lookup(t, r, 2, "") != retained || lookup(t, r, 3, "pay") != changed {
		t.Fatal("checkpoint published the wrong survivors")
	}
	lookup(t, r, 4, "")
}

func TestResetAbandonsStagedCut(t *testing.T) {
	for _, cause := range []string{"explicit", "denied", "history gap"} {
		t.Run(cause, func(t *testing.T) {
			w := newWorld(t, 1)
			id := insert(t, w, 0)
			visible := map[locus.ID]Value{id: {Key: 8, Version: 1, Data: []byte("old")}}
			w.publish(0, visible)
			s := senderFor(t, &annotatedSource{world: w}, 1)
			r := receiverFor(t, 1, 3)
			apply := func(o Offer) error { return r.Apply(o.Event) }
			until(t, s, apply, func() bool { return r.Position().Revision == 1 })
			w.publish(s.last.Spatial, map[locus.ID]Value{id: {Key: 8, Version: 2, Data: []byte("new")}})
			// Stage the replacement, then abandon its unpublished checkpoint.
			var staged bool
			until(t, s, func(o Offer) error {
				staged = o.Kind == Update
				return apply(o)
			}, func() bool { return staged })
			lookup(t, r, 8, "old")
			published := "old"
			switch cause {
			case "explicit":
				s.Reset()
				s.Reset()
			case "denied":
				var refused bool
				until(t, s, func(o Offer) error {
					if o.Kind != Checkpoint {
						t.Fatalf("expected checkpoint, got %+v", o)
					}
					refused = true
					return ErrDenied
				}, func() bool { return refused })
			case "history gap":
				// Commit the cut, then lose the next retained revision.
				until(t, s, apply, func() bool { return r.Position().Revision == 2 })
				published = "new"
				w.base = 3
				w.history = nil
			}
			if w.pin != (Cut{}) || w.releases != 2 {
				t.Fatalf("before the next step: pin %v, releases %d, want no pin and two releases", w.pin, w.releases)
			}
			w.publish(0, visible)
			var resets int
			until(t, s, func(o Offer) error {
				if o.Kind == Reset {
					resets++
					lookup(t, r, 8, published)
					if o.Position != (Position{2, 0}) || o.Entity != (locus.ID{}) || o.Spatial != 0 ||
						o.Key != 0 || o.Observation != 0 || len(o.Data) != 0 || w.pin != (Cut{}) {
						t.Fatalf("invalid reset %+v with pin %v", o, w.pin)
					}
					if resets == 1 {
						return fmt.Errorf("reset pending: %w", iox.ErrWouldBlock)
					}
				}
				return apply(o)
			}, func() bool { return r.Position() == (Position{2, 0}) })
			if _, _, ok := r.Lookup(8); ok || w.opens != 1 || w.releases != 2 {
				t.Fatalf("reset left a view or source pin: opens %d releases %d", w.opens, w.releases)
			}
			revision := w.base + uint64(len(w.history))
			until(t, s, apply, func() bool { return r.Position() == (Position{2, revision}) })
			if obs := lookup(t, r, 8, "old"); obs != 1 || w.opens != 2 || w.releases != 3 || resets != 2 {
				t.Fatalf("new observation %d, opens %d releases %d, resets %d", obs, w.opens, w.releases, resets)
			}
		})
	}
}

func TestSourceIdentityAndMembership(t *testing.T) {
	for _, name := range []string{"zero key", "duplicate key", "changed key", "reassigned key", "new owner of previous key", "spatial bound"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 1)
			a, b := insert(t, w, 0), insert(t, w, 1)
			values := map[locus.ID]Value{a: {Key: 1}, b: {Key: 2}}
			w.publish(0, values)
			limit, want := 2, ErrSequence
			switch name {
			case "zero key":
				values[a] = Value{}
			case "duplicate key":
				values[b] = values[a]
			case "new owner of previous key":
				delete(values, b) // Its first visible key still belongs to a.
			case "spatial bound":
				delete(values, b) // Even an ineligible spatial member counts.
				limit, want = 1, ErrLimit
			}
			s := senderFor(t, w, limit)
			r := receiverFor(t, 2, 0)
			apply := func(o Offer) error { return r.Apply(o.Event) }
			switch name {
			case "changed key", "reassigned key", "new owner of previous key":
				until(t, s, apply, func() bool { return r.Position().Revision == 1 })
				key := uint64(1)
				if name == "changed key" {
					key = 3
				}
				w.publish(s.last.Spatial, map[locus.ID]Value{b: {Key: key}})
			}
			var failure error
			for range 64 {
				failure = s.Step(apply)
				if failure != nil {
					break
				}
			}
			if failure != want || s.Step(apply) != want || w.pin != (Cut{}) {
				t.Fatalf("source failure %v, expected %v, pin %v", failure, want, w.pin)
			}
		})
	}
}

func TestRecoveryDenialEndsSender(t *testing.T) {
	w := newWorld(t, 1)
	id := insert(t, w, 0)
	w.publish(0, map[locus.ID]Value{id: {Key: 1, Data: []byte("held")}})
	s := senderFor(t, w, 1)
	if err := s.Step(nil); err != ErrInvalid || w.opens != 0 {
		t.Fatal("a missing sink advanced the source")
	}
	var events []Kind
	denied := fmt.Errorf("admit: %w", ErrDenied)
	admit := func(o Offer) error {
		events = append(events, o.Kind)
		if o.Kind == Reset {
			return nil
		}
		return denied
	}
	var err error
	for range 64 {
		if err = s.Step(admit); err != nil {
			break
		}
	}
	if err != denied || s.Step(admit) != denied || !slices.Equal(events, []Kind{Enter, Reset, Enter}) || w.releases != 2 {
		t.Fatalf("admissions %v, failure %v, releases %d", events, err, w.releases)
	}
	if len(s.next) != 0 || s.next[:cap(s.next)][0].data != nil {
		t.Fatal("terminal refusal kept a payload from the released source cut")
	}
	if err := s.Close(); err != nil || s.Step(admit) != ErrClosed {
		t.Fatalf("close after denial: %v", err)
	}
}

func TestProjectionAllocations(t *testing.T) {
	w := newWorld(t, 1)
	id := insert(t, w, 0)
	w.publish(0, map[locus.ID]Value{id: {Key: 11}})
	s := senderFor(t, w, 1)
	r := receiverFor(t, 1, 1)
	apply := func(o Offer) error { return r.Apply(o.Event) }
	until(t, s, apply, func() bool { return r.Position().Revision == 1 })
	for i := range 101 {
		w.publish(s.last.Spatial, map[locus.ID]Value{id: {Key: 11, Version: uint64(i + 1), Data: []byte{byte(i)}}})
	}
	allocs := testing.AllocsPerRun(100, func() {
		next := r.Position().Revision + 1
		for r.Position().Revision != next {
			if err := s.Step(apply); err != nil {
				panic(err)
			}
		}
	})
	if allocs != 0 {
		t.Fatalf("allocations per prepared update and checkpoint: %g", allocs)
	}
}

func TestQueuedWholeValue(t *testing.T) {
	w := newWorld(t, 1)
	id := insert(t, w, 0)
	data := make([]byte, 1<<17)
	data[len(data)-1] = 17
	w.publish(0, map[locus.ID]Value{id: {Key: 4, Data: data}})
	s := senderFor(t, w, 1)
	r := receiverFor(t, 1, len(data))
	var queue []Event
	until(t, s, func(o Offer) error {
		e := o.Event
		e.Data = slices.Clone(e.Data)
		queue = append(queue, e)
		return nil
	}, func() bool { return w.releases != 0 })
	if len(queue) != 2 || queue[0].Kind != Enter || queue[1].Kind != Checkpoint ||
		len(queue[0].Data) != len(data) || r.Position().Revision != 0 {
		t.Fatalf("queued %d events for %d bytes, receiver at %v", len(queue), len(data), r.Position())
	}
	// The producer may reuse its bytes after release. The consumer can apply
	// the queued events on its own schedule.
	clear(data)
	for _, e := range queue {
		if err := r.Apply(e); err != nil {
			t.Fatal(err)
		}
	}
	_, got, ok := r.Lookup(4)
	if !ok || len(got) != len(data) || got[len(got)-1] != 17 {
		t.Fatal("queued value was lost when the source released its cut")
	}
}
