// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"errors"
	"hash/maphash"
	"math"
	"slices"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
)

type phase uint8

const (
	openWatch phase = iota
	initial
	nextCut
	readGeometry
	project
	removals
	values
	reset
)

// Sender projects one observer's pinned cuts. Use a single owner for all calls.
// Construct with NewSender and call Close when the observation ends.
type Sender struct {
	source              Source
	recovering, stopped bool
	failure             error

	watch              locus.Subscription
	cut, last          Cut
	pinned, rebuild    bool
	phase              phase
	through            locus.Version
	group              locus.Version // Spatial version of the last applied change.
	rows               []locus.Change
	head, count        int
	seed               maphash.Seed
	buckets            []bucket
	inside             []resident
	prev               []member
	next               []projected
	names              int
	visits             int // Scheduled value visits, indexed by cursor.
	generation, serial uint64
	cursor             int
}

// NewSender bounds the complete spatial membership by entities and reserves
// changes slots for unread crossings. Both bounds must be positive.
func NewSender(source Source, entities, changes int) (*Sender, error) {
	if source == nil || !fitsTable[locus.Change](changes, 1) || !fitsTable[bucket](entities, 1) ||
		!fitsTable[resident](entities, 2) || !fitsTable[member](entities, 1) || !fitsTable[projected](entities, 1) {
		return nil, ErrInvalid
	}
	// A partial spatial version fits the union of its previous and next sets.
	return &Sender{source: source, generation: 1, rows: make([]locus.Change, changes),
		seed: maphash.MakeSeed(), buckets: make([]bucket, entities),
		inside: make([]resident, 0, 2*entities), prev: make([]member, 0, entities),
		next: make([]projected, 0, entities)}, nil
}

// Reset releases the current source cut before returning. Step offers the
// anonymous reset. Calls before its acceptance coalesce into one generation change.
func (s *Sender) Reset() {
	if !s.stopped && s.failure == nil {
		s.phase = reset
		s.release()
	}
}

// Close releases a pinned cut and cancels the watch. Retry Close on
// iox.ErrWouldBlock. Once Close begins, Step returns ErrClosed.
func (s *Sender) Close() error {
	s.stopped = true
	s.release()
	*s = Sender{stopped: true, watch: s.watch}
	return s.cancelWatch()
}

func (s *Sender) release() {
	if s.pinned {
		clear(s.next)
		s.next = s.next[:0]
		s.source.Release(s.cut)
		s.pinned = false
	}
}

func (s *Sender) discard() error {
	if s.through == 0 && s.watch.Version() == 0 {
		return nil
	}
	for i := range s.inside {
		s.bucket(s.inside[i].id).inside = 0
	}
	for i := range s.prev {
		s.bucket(s.prev[i].id).away = 0
	}
	s.names, s.visits, s.rebuild = 0, 0, false
	clear(s.inside)
	clear(s.prev)
	s.inside, s.prev = s.inside[:0], s.prev[:0]
	n := min(s.count, len(s.rows)-s.head)
	clear(s.rows[s.head : s.head+n])
	clear(s.rows[:s.count-n])
	s.head, s.count = 0, 0
	s.through, s.group = 0, 0
	s.cursor = 0
	return s.cancelWatch()
}

func (s *Sender) cancelWatch() error {
	if err := s.watch.Cancel(); err != nil {
		return err
	}
	s.watch = locus.Subscription{}
	return nil
}

func (s *Sender) geometry() error {
	if s.count != 0 && s.rows[s.head].Version <= s.cut.Spatial {
		row := s.rows[s.head]
		if row.Version != s.group {
			if len(s.inside) > cap(s.prev) {
				return ErrLimit
			}
			s.group = row.Version
		}
		s.rows[s.head] = locus.Change{}
		s.head = (s.head + 1) % len(s.rows)
		s.count--
		return s.move(row.ID, row.Kind, cap(s.inside))
	}
	if s.through >= s.cut.Spatial {
		if len(s.inside) > cap(s.prev) {
			return ErrLimit
		}
		s.phase = project
		return nil
	}
	if s.watch.Version() == 0 {
		return locus.ErrClosed
	}
	return s.prefetch()
}

// Reserve a contiguous span before consuming the watch. The completed frontier
// and the versions on individual rows are independent.
func (s *Sender) prefetch() error {
	if s.watch.Version() == 0 || s.count == len(s.rows) {
		return iox.ErrWouldBlock
	}
	tail := (s.head + s.count) % len(s.rows)
	room := min(len(s.rows)-s.count, len(s.rows)-tail)
	before := s.through
	batch, err := s.watch.Read(s.rows[tail:tail+room], 8)
	if err != nil && err != iox.ErrMore && err != iox.ErrWouldBlock {
		return err
	}
	s.through = batch.Through
	s.count += batch.Count
	if batch.Closed != 0 {
		// Read released the watch. Its final rows still belong to their cuts.
		s.watch = locus.Subscription{}
	}
	if err == iox.ErrWouldBlock && batch.Count == 0 && s.through == before {
		return iox.ErrWouldBlock
	}
	return nil
}

func (s *Sender) capture(slot int) error {
	r := &s.inside[slot]
	v, eligible := s.source.Value(s.cut, r.id)
	if !eligible {
		if r.link < 0 {
			r.link = s.prev[-r.link-1].link
		}
		return nil
	}
	if v.Key == 0 {
		return ErrSequence
	}
	m := projected{slot: slot, name: name{key: v.Key}, version: v.Version}
	i := 0
	if r.link < 0 {
		i = -r.link
		old := &s.prev[i-1]
		if old.key != v.Key || old.observation == 0 {
			return ErrSequence
		}
		m.observation = old.observation
		if i != len(s.next)+1 {
			// Release this position before another binding can occupy it.
			r.link = old.link
			old.observation = 0
		}
		if old.version != v.Version {
			m.kind = Update
		}
	} else {
		// A fresh entity cannot take any previous key or a key
		// already reserved by another arrival in this cut.
		p := s.keyLink(v.Key)
		if *p != 0 {
			return ErrSequence
		}
		if s.serial == math.MaxUint64 {
			return ErrLimit
		}
		*p = -(len(s.next) + 1)
		s.serial++
		m.kind, m.observation = Enter, s.serial
	}
	if m.kind != 0 {
		m.data = slices.Clip(v.Data)
	}
	// At most one eligible value per member of a completed spatial cut.
	s.next = s.next[:len(s.next)+1]
	s.next[len(s.next)-1] = m
	if i != len(s.next) {
		s.rebuild = true
	} else if !s.rebuild && m.kind == Update {
		// Every row so far is a survivor. Its name is indexed in prev,
		// leaving the new rows' tree links free for the update positions.
		s.next[s.visits].child[0] = i - 1
		s.visits++
	}
	return nil
}

// Step advances a projection and calls admit at most once. A nil return from
// admit accepts the entire event. Returning iox.ErrWouldBlock accepts nothing.
// Return iox.ErrMore after accepting part of an event. Step reports progress
// and reoffers the same whole event until acceptance, reset or close. The sink
// keeps its position. It must handle a reset after a prefix or end delivery.
// Data is read-only and borrowed for the call. A sink retaining it must copy it.
// Calls to admit and Source must not reenter the sender.
// Source and admission callbacks may wrap their error signals.
//
// A nil Step result means progress, including internal work. ErrWouldBlock
// means retry when the source or sink can progress. A gap or denial while
// projecting a cut releases its pin and schedules an anonymous reset.
// A repeated failure during recovery is terminal.
// After the watch closes, Step returns locus.ErrClosed for a cut beyond its
// final completed spatial version.
func (s *Sender) Step(admit func(Offer) error) error {
	if s.stopped {
		return ErrClosed
	}
	if s.failure != nil {
		return s.failure
	}
	if admit == nil {
		return ErrInvalid
	}
	if s.phase == reset || s.phase == openWatch {
		// A busy writer can delay cancellation past the reset. Finish retiring
		// the old watch before accepting a new one from Open.
		if err := s.discard(); err != nil && (err != iox.ErrWouldBlock || s.phase == openWatch) {
			return s.result(err)
		}
	}
	return s.result(s.advance(admit))
}

// Keep the offer current. A partial acceptance already made progress. On a
// refusal, a bounded watch read can free history for other writers.
func (s *Sender) incompleteOffer(kind Kind, err error) error {
	switch iox.Classify(err) {
	case iox.OutcomeMore:
		return nil
	case iox.OutcomeWouldBlock:
		if kind != Reset {
			return s.prefetch()
		}
		return iox.ErrWouldBlock
	}
	return err
}

func (s *Sender) result(err error) error {
	switch {
	case err == nil:
		return nil
	case iox.IsWouldBlock(err):
		return iox.ErrWouldBlock
	case s.phase != reset && s.phase != openWatch && !s.recovering && (errors.Is(err, ErrGap) || errors.Is(err, ErrDenied)):
		s.Reset()
		return nil
	default:
		s.failure = err
		s.release()
		return err
	}
}

func (s *Sender) advance(admit func(Offer) error) error {
	pos := Position{s.generation, s.cut.Revision}
	switch s.phase {
	case openWatch:
		w, cut, err := s.source.Open()
		if err != nil {
			return err
		}
		s.watch, s.cut, s.pinned = w, cut, true
		activation := w.Version()
		// Registration preserves membership at the immediately preceding version.
		if activation == 0 || cut.Spatial == 0 || cut.Spatial < activation-1 || cut.Revision == 0 || cut.Revision < s.last.Revision {
			return ErrSequence
		}
		s.through, s.phase = activation, initial
	case initial:
		var entities [1]locus.Entity
		n, err := s.watch.Initial(entities[:], 8)
		if err != nil && err != iox.ErrMore {
			return err
		}
		if err == nil {
			s.phase = project
			if s.through < s.cut.Spatial {
				s.phase = readGeometry
			}
		}
		if n != 0 {
			return s.move(entities[0].ID, locus.Enter, cap(s.prev))
		}
	case nextCut:
		cut, err := s.source.Next(s.last)
		if err != nil {
			if iox.IsWouldBlock(err) {
				return s.prefetch()
			}
			return err
		}
		s.cut, s.pinned = cut, true
		if cut.Revision == 0 || cut.Revision != s.last.Revision+1 || cut.Spatial < s.last.Spatial {
			return ErrSequence
		}
		s.phase = readGeometry
	case readGeometry:
		if err := s.geometry(); err != nil || s.phase != project {
			return err
		}
		// Cross exhausted phases in this visit. Processing a row or making
		// an offer still ends the visit.
		fallthrough
	case project:
		if s.cursor < len(s.inside) {
			slot := s.cursor
			s.cursor++
			return s.capture(slot)
		}
		if s.rebuild || len(s.next) != len(s.prev) {
			s.names, s.visits, s.rebuild = 0, len(s.next), true
		}
		s.cursor, s.phase = 0, removals
		fallthrough
	case removals:
		if s.rebuild && s.cursor < len(s.prev) {
			m := &s.prev[s.cursor]
			same := s.cursor < len(s.next) && s.next[s.cursor].observation == m.observation
			if m.observation != 0 && !same {
				if err := admit(Offer{Event: Event{Kind: Leave, Position: pos, Key: m.key, Observation: m.observation}, Entity: m.id, Spatial: s.cut.Spatial}); err != nil {
					return s.incompleteOffer(Leave, err)
				}
				// Every away row leaves. No more arrivals can consult
				// this chain until the next spatial pass.
				s.bucket(m.id).away = 0
			}
			if !same {
				*m = member{}
			}
			s.cursor++
			return nil
		}
		if s.rebuild {
			s.prev = s.prev[:len(s.next)]
		}
		s.cursor, s.phase = 0, values
		fallthrough
	case values:
		if s.cursor < s.visits {
			i := s.cursor
			if !s.rebuild {
				i = s.next[i].child[0]
			}
			m := &s.next[i]
			if m.kind != 0 {
				event := Event{Kind: m.kind, Position: pos, Key: m.key, Observation: m.observation, Data: m.data}
				if err := admit(Offer{Event: event, Entity: s.inside[m.slot].id, Spatial: s.cut.Spatial}); err != nil {
					return s.incompleteOffer(m.kind, err)
				}
				m.data = nil
			}
			s.retain(i, m)
			s.cursor++
			return nil
		}
		// The exhausted value cursor keeps the checkpoint pending on refusal.
		if err := admit(Offer{Event: Event{Kind: Checkpoint, Position: pos}, Spatial: s.cut.Spatial}); err != nil {
			return s.incompleteOffer(Checkpoint, err)
		}
		// Every value visit already returned its payload reference.
		s.next, s.visits, s.rebuild = s.next[:0], 0, false
		s.last, s.cursor, s.phase = s.cut, 0, nextCut
		s.recovering = false
		s.release()
	case reset:
		if s.generation == math.MaxUint64 {
			return ErrLimit
		}
		if err := admit(Offer{Event: Event{Kind: Reset, Position: Position{Generation: s.generation + 1}}}); err != nil {
			return s.incompleteOffer(Reset, err)
		}
		s.generation++
		s.recovering = true
		s.serial, s.phase = 0, openWatch
	}
	return nil
}
