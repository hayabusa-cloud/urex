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

type row[R, M comparable] struct {
	room    R
	member  M
	visible bool
	version uint64
	length  int
}

type entity struct {
	key   uint64
	id    locus.ID
	shape locus.Shape
	cell  int
}

// Each revision after the baseline changes exactly one actor. Its cell
// stays readable even if a later revision moves it into the undo ring.
type change struct {
	actor, cell int
	spatial     locus.Version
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
	recent    []change
	undo      []int
	rows      []row[R, M] // Head and undo cells, then one cursor per view.
	data      []byte
	views     []*View[R, M]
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
	// One complete head, one row per earlier revision and one private
	// baseline per view. Check both the cell count and the two slabs.
	past := c.History - 1
	if c.Views >= (math.MaxInt-past)/n || c.History > math.MaxInt/int(unsafe.Sizeof(change{})) {
		return nil, interest.ErrInvalid
	}
	count := (c.Views+1)*n + past
	if count > math.MaxInt/int(unsafe.Sizeof(row[R, M]{})) || c.Payload > math.MaxInt/count {
		return nil, interest.ErrInvalid
	}
	space, err := locus.New(locus.Config{Dimensions: 2, Entities: n, Subscriptions: c.Watches, Snapshots: 1, Writers: 1})
	if err != nil {
		return nil, err
	}
	w := &World[R, M]{
		config: c, space: space, entities: make([]entity, n),
		index: make(map[uint64]int, n), byID: make(map[locus.ID]int, n),
		head: interest.Cut{Revision: 1}, recent: make([]change, c.History), undo: make([]int, past),
		rows: make([]row[R, M], count), data: make([]byte, count*c.Payload),
		views: make([]*View[R, M], c.Views),
	}
	for i := range w.undo {
		w.undo[i] = n + i
	}
	for i, a := range actors {
		if _, found := w.index[a.Key]; found || a.Key == 0 || len(a.Data) > c.Payload {
			return nil, interest.ErrInvalid
		}
		id, v, err := space.Insert(a.Shape)
		if err != nil {
			return nil, err
		}
		w.entities[i] = entity{a.Key, id, a.Shape, i}
		w.index[a.Key], w.byID[id] = i, i
		w.head.Spatial = v
		w.store(i, a)
	}
	return w, nil
}

// Revision is the last committed application revision.
func (w *World[R, M]) Revision() uint64 { return w.head.Revision }

func (w *World[R, M]) current(i int) *row[R, M] { return &w.rows[w.entities[i].cell] }

func (w *World[R, M]) bytes(cell int) []byte {
	start := cell * w.config.Payload
	end := start + w.rows[cell].length
	return w.data[start:end:end]
}

func (w *World[R, M]) store(cell int, a Actor) {
	r := &w.rows[cell]
	r.visible = a.Visible
	r.version = w.Revision()
	start := cell * w.config.Payload
	r.length = copy(w.data[start:start+w.config.Payload], a.Data)
}

func (w *World[R, M]) copyRow(dst, src int) {
	w.rows[dst] = w.rows[src]
	copy(w.bytes(dst), w.bytes(src))
}

// At revision q, the displaced cell stays in undo until q+H-1. By then
// even the most recent step that could name it (q-1) has expired.
// With H=1 only the head is readable and the actor changes in place.
func (w *World[R, M]) advance(i int, spatial locus.Version) (old, next int) {
	e := &w.entities[i]
	old = e.cell
	if len(w.undo) != 0 {
		j := (w.head.Revision - 1) % uint64(len(w.undo))
		e.cell, w.undo[j] = w.undo[j], old
	}
	w.recent[w.head.Revision%uint64(len(w.recent))] = change{i, e.cell, spatial}
	w.head = interest.Cut{Revision: w.head.Revision + 1, Spatial: spatial}
	return old, e.cell
}

func (w *World[R, M]) membership(i int, room R, member M) {
	old, next := w.advance(i, w.head.Spatial)
	if old != next {
		w.copyRow(next, old)
	}
	r := &w.rows[next]
	r.room, r.member = room, member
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
	old, next := w.advance(i, v)
	w.rows[next] = w.rows[old]
	w.store(next, a)
	return nil
}

// CanSeat is the precondition to check on the same owner turn as admission.
// Reserve one revision for installation and one for eventual departure.
func (w *World[R, M]) CanSeat(key uint64) bool {
	i, ok := w.index[key]
	var zero M
	return !w.closed && ok && w.current(i).member == zero && math.MaxUint64-w.Revision() >= w.occupants+2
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
	w.membership(w.index[key], room, member)
	w.occupants++
	return nil
}

// Leave invalidates local access immediately. The owner must still close
// the returned view, if any. A stale departure cannot evict a successor.
func (w *World[R, M]) Leave(key uint64, member M) (*View[R, M], error) {
	i, ok := w.index[key]
	var empty M
	var absent R
	if w.closed || !ok || member == empty || w.current(i).member != member {
		return nil, interest.ErrInvalid
	}
	w.membership(i, absent, empty)
	w.occupants--
	for _, v := range w.views {
		if v != nil && v.live && v.actor == i {
			v.end()
			return v, nil
		}
	}
	return nil, nil
}

// Close seals the world after all views settle. Leave active seats first.
func (w *World[R, M]) Close() error {
	if w.closed {
		return nil
	}
	if w.occupants != 0 {
		return iox.ErrWouldBlock
	}
	for _, v := range w.views {
		if v != nil {
			return iox.ErrWouldBlock
		}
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
