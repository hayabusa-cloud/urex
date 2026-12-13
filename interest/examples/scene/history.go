// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package scene supplies coherent application revisions to spatial interest.
// One serialized owner controls the world, all views and their permissions.
package scene

import (
	"math"
	"unsafe"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex/interest"
)

// Actor describes a stable nonzero key in a two-dimensional world.
// Data is copied on entry. A view tests Shape at the requested revision.
// To publish a row, Visible must hold both at that revision and at the
// current head. The same membership must still be in the observer's room.
type Actor struct {
	Key     uint64
	Shape   locus.Shape
	Visible bool
	Data    []byte
}

// Config bounds recent revisions, simultaneous views (including closing
// views), watch slots and payload bytes per actor.
type Config struct{ History, Views, Watches, Payload int }

type seat[R, M comparable] struct {
	room   R
	member M
}

// A seat edit connects vacancy and exactly one occupancy. The same
// operation replays it from the previous image and undoes it from the next.
func (s *seat[R, M]) toggle(occupied seat[R, M]) {
	var zero M
	if s.member == zero {
		*s = occupied
	} else {
		*s = seat[R, M]{}
	}
}

type value struct {
	visible bool
	version uint64
	length  int
}

type entity struct {
	key   uint64
	id    locus.ID
	shape locus.Shape
	cell  int
	view  int // Active slot, or -1. Older views can still be closing.
}

// Each revision edits one actor's value or seat. On a seat edit the
// displaced value slot passes through unchanged and after is negative.
type change[R, M comparable] struct {
	actor         int
	before, after int
	spatial       locus.Version
	occupied      seat[R, M]
}

// World retains a fixed set of actors across room changes. Use the pointer
// returned by New. Room and membership values must support Go equality,
// including any dynamic values in interface fields. Zero denotes absence.
type World[R, M comparable] struct {
	config    Config
	space     *locus.Space
	entities  []entity
	index     map[uint64]int
	byID      map[locus.ID]int
	head      interest.Cut
	recent    []change[R, M]
	seats     []seat[R, M] // Head, then one private image per view.
	values    []value      // Head and view capacity plus History-1 displaced values.
	data      []byte
	views     []*View[R, M] // Each registration owns a private image through Close.
	free      []int
	occupants uint64
	closed    bool
}

// New starts at revision one with all actors unseated. Configuration and
// provisioning are outside the application turn.
func New[R, M comparable](c Config, actors []Actor) (*World[R, M], error) {
	n := len(actors)
	if n == 0 || c.History < 1 || c.Views < 1 || c.Watches < 1 || c.Payload < 0 {
		return nil, interest.ErrInvalid
	}
	// Only a value edit needs a displaced payload. All seats are
	// indexed by actor, independently of the rotating value cells.
	past := c.History - 1
	if c.Views >= (math.MaxInt-past)/n || c.History > math.MaxInt/int(unsafe.Sizeof(change[R, M]{})) {
		return nil, interest.ErrInvalid
	}
	slots := (c.Views + 1) * n
	count := slots + past
	if unsafe.Sizeof(seat[R, M]{}) > uintptr(math.MaxInt/slots) ||
		count > math.MaxInt/int(unsafe.Sizeof(value{})) || c.Payload > math.MaxInt/count {
		return nil, interest.ErrInvalid
	}
	space, err := locus.New(locus.Config{Dimensions: 2, Entities: n, Subscriptions: c.Watches, Snapshots: 1, Writers: 1})
	if err != nil {
		return nil, err
	}
	w := &World[R, M]{
		config: c, space: space, entities: make([]entity, n),
		index: make(map[uint64]int, n), byID: make(map[locus.ID]int, n),
		head: interest.Cut{Revision: 1}, recent: make([]change[R, M], c.History),
		seats: make([]seat[R, M], slots), values: make([]value, count), data: make([]byte, count*c.Payload),
		views: make([]*View[R, M], c.Views), free: make([]int, c.Views),
	}
	for i := range w.free {
		w.free[i] = i
	}
	// Slot zero receives the first edit. Every other slot supplies a spare.
	for j := 1; j < len(w.recent); j++ {
		w.recent[j].before = slots + j - 1
	}
	for i, a := range actors {
		if _, found := w.index[a.Key]; found || a.Key == 0 || len(a.Data) > c.Payload {
			return nil, interest.ErrInvalid
		}
		id, v, err := space.Insert(a.Shape)
		if err != nil {
			return nil, err
		}
		w.entities[i] = entity{key: a.Key, id: id, shape: a.Shape, cell: i, view: -1}
		w.index[a.Key], w.byID[id] = i, i
		w.head.Spatial = v
		w.store(i, a)
	}
	return w, nil
}

// Revision is the last committed application revision.
func (w *World[R, M]) Revision() uint64 { return w.head.Revision }

func (w *World[R, M]) bytes(cell int) []byte {
	start := cell * w.config.Payload
	end := start + w.values[cell].length
	return w.data[start:end:end]
}

func (w *World[R, M]) store(cell int, a Actor) {
	r := &w.values[cell]
	r.visible = a.Visible
	r.version = w.Revision()
	start := cell * w.config.Payload
	r.length = copy(w.data[start:start+w.config.Payload], a.Data)
}

func (w *World[R, M]) copyValue(dst, src int) {
	w.values[dst] = w.values[src]
	copy(w.bytes(dst), w.bytes(src))
}

// Revision q goes in slot (q-2) mod H. The following slot still serves
// forward replay, but its preceding image has expired. Take its backward
// link for this edit. With H=1 no backward link is ever used.
func (w *World[R, M]) advance(i int, spatial locus.Version) *change[R, M] {
	j := int((w.head.Revision - 1) % uint64(len(w.recent)))
	next := j + 1
	if next == len(w.recent) {
		next = 0
	}
	c := &w.recent[j]
	c.actor, c.spatial, c.before = i, spatial, w.recent[next].before
	w.head = interest.Cut{Revision: w.head.Revision + 1, Spatial: spatial}
	return c
}

func (w *World[R, M]) changeSeat(i int, occupied seat[R, M]) {
	c := w.advance(i, w.head.Spatial)
	c.after, c.occupied = -1, occupied
	w.seats[i].toggle(occupied)
}

// Update changes geometry, visibility and payload in one turn. A refused
// spatial change consumes no application revision.
func (w *World[R, M]) Update(a Actor) error {
	if w.closed {
		return interest.ErrClosed
	}
	i, ok := w.index[a.Key]
	if !ok || len(a.Data) > w.config.Payload {
		return interest.ErrInvalid
	}
	if math.MaxUint64-w.Revision() <= w.occupants {
		return interest.ErrLimit
	}
	// A stationary update keeps the last geometry frontier, even if
	// intervening watch registrations advanced the space version.
	v := w.head.Spatial
	e := &w.entities[i]
	if e.shape != a.Shape {
		var err error
		v, err = w.space.Replace(e.id, a.Shape)
		if err != nil {
			return err
		}
		e.shape = a.Shape
	}
	c := w.advance(i, v)
	if len(w.recent) > 1 {
		e.cell, c.before = c.before, e.cell
	}
	c.after, c.occupied = e.cell, seat[R, M]{}
	w.store(e.cell, a)
	return nil
}

// CanSeat is the precondition to check on the same owner turn as admission.
// Reserve one revision for installation and one for eventual departure.
func (w *World[R, M]) CanSeat(key uint64) bool {
	i, ok := w.index[key]
	var zero M
	return !w.closed && ok && w.seats[i].member == zero && math.MaxUint64-w.Revision() >= w.occupants+2
}

// Seat applies an effective admission. The caller supplies unique, fresh
// incarnations and keeps room and membership stable until Leave. Each
// identity must equal itself so later checks can recognize the same seat.
func (w *World[R, M]) Seat(key uint64, room R, member M) error {
	var empty M
	var absent R
	if member == empty || room == absent || member != member || room != room || !w.CanSeat(key) {
		return interest.ErrInvalid
	}
	w.changeSeat(w.index[key], seat[R, M]{room, member})
	w.occupants++
	return nil
}

// Leave invalidates local access immediately. The owner must still close
// the returned view, if any. A stale departure cannot evict a successor.
func (w *World[R, M]) Leave(key uint64, member M) (*View[R, M], error) {
	i, ok := w.index[key]
	var empty M
	if w.closed || !ok || member == empty || w.seats[i].member != member {
		return nil, interest.ErrInvalid
	}
	w.changeSeat(i, w.seats[i])
	w.occupants--
	if slot := w.entities[i].view; slot >= 0 {
		v := w.views[slot]
		v.end()
		return v, nil
	}
	return nil, nil
}

// Close seals the world after all views settle. Leave active seats first.
func (w *World[R, M]) Close() error {
	if w.closed {
		return nil
	}
	if w.occupants != 0 || len(w.free) != len(w.views) {
		return iox.ErrWouldBlock
	}
	if _, err := w.space.Close(); err != nil {
		return err
	}
	w.closed = true
	return nil
}

// Settled reports whether all source pins and spatial subscriptions have returned.
func (w *World[R, M]) Settled() bool {
	// Close requires every registered view to have returned its cursor.
	return w.closed && w.space.Settled()
}
