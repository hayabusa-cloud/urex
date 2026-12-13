// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import (
	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex/interest"
)

// Disclosure asks for current permission. Enter and Update identify the
// target membership and value version. Leave identifies the previous ones.
// Observation names the visible interval within this view and generation.
// It is zero for Checkpoint and Reset. A Checkpoint with nonzero Key checks
// one target row, even if unchanged. Each attempt visits rows in actor
// declaration order and stops at the first refusal. A zero Key checks
// the marker after every row was granted.
// Reset is anonymous.
type Disclosure[M comparable] struct {
	Observer    M
	Kind        interest.Kind
	Position    interest.Position
	Key         uint64
	Observation uint64
	Member      M
	Version     uint64
}

// Permit runs synchronously at release. Return nil to authorize,
// iox.ErrWouldBlock to retry or interest.ErrDenied to withhold disclosure.
// Do not reenter the world or change authority during the offer.
type Permit[M comparable] func(Disclosure[M]) error

// View is a distinct delivery lifetime, including when a seat reattaches.
// Use the exact pointer returned by Attach. Do not copy a View. Serialize
// all operations on the world owner.
type View[R, M comparable] struct {
	slot   int
	member M
	permit Permit[M]
	source source[R, M]
	sender *interest.Sender
	peer   *interest.Receiver
	target targets
}

type priorValue[M comparable] struct {
	key     uint64
	member  M
	version uint64
}

type source[R, M comparable] struct {
	world      *World[R, M]
	actor      int
	region     locus.Shape
	activation locus.Version
	base       int // First cell in this view's private image.
	cut        interest.Cut
	prior      priorValue[M]
}

// Attach provisions a view for an admitted member. Step opens the watch.
// Lack of a view or watch slot leaves the seat intact.
func (w *World[R, M]) Attach(key uint64, m M, region locus.Shape, permit Permit[M]) (*View[R, M], error) {
	i, ok := w.index[key]
	var empty M
	if w.closed || !ok || m == empty || w.seats[i].member != m || region.Dimensions() != 2 || permit == nil {
		return nil, interest.ErrInvalid
	}
	if w.entities[i].view >= 0 {
		return nil, interest.ErrInvalid
	}
	if len(w.free) == 0 {
		return nil, iox.ErrWouldBlock
	}
	slot := w.free[len(w.free)-1]
	n := len(w.entities)
	v := &View[R, M]{slot: slot, member: m, permit: permit}
	v.source = source[R, M]{world: w, actor: i, region: region, base: (slot + 1) * n}
	sender, err := interest.NewSender(&v.source, n, 1)
	if err != nil {
		return nil, err
	}
	peer, err := interest.NewReceiver(n, w.config.Payload)
	if err != nil {
		return nil, err
	}
	v.sender, v.peer = sender, peer
	v.target = newTargets(n)
	w.free = w.free[:len(w.free)-1]
	w.views[slot] = v
	w.entities[i].view = slot
	return v, nil
}

func (s *source[R, M]) Open() (locus.Subscription, interest.Cut, error) {
	w := s.world
	watch, err := w.space.Watch(s.region)
	if err != nil {
		return locus.Subscription{}, interest.Cut{}, err
	}
	s.activation = watch.Version()
	copy(w.seats[s.base:], w.seats[:len(w.entities)])
	for i := range w.entities {
		w.copyValue(s.base+i, w.entities[i].cell)
	}
	s.cut = interest.Cut{Revision: w.Revision(), Spatial: s.activation}
	return watch, s.cut, nil
}

func (s *source[R, M]) Next(after interest.Cut) (interest.Cut, error) {
	w := s.world
	if after != s.cut || after.Revision == 0 {
		return interest.Cut{}, interest.ErrSequence
	}
	if after.Revision == w.Revision() {
		return interest.Cut{}, iox.ErrWouldBlock
	}
	if w.Revision()-after.Revision > uint64(len(w.recent)) {
		return interest.Cut{}, interest.ErrGap
	}
	// The sender advances only from its last accepted checkpoint. Every
	// other actor already has the correct row in this view's image.
	c := &w.recent[(after.Revision-1)%uint64(len(w.recent))]
	// Only this actor can leave the fixed projection. Its seat and value
	// may change again before permission to name the departure is granted.
	dst := s.base + c.actor
	s.prior = priorValue[M]{w.entities[c.actor].key, w.seats[dst].member, w.values[dst].version}
	if c.after < 0 {
		w.seats[dst].toggle(c.occupied)
	} else {
		w.copyValue(dst, c.after)
	}
	s.cut = interest.Cut{Revision: after.Revision + 1, Spatial: max(s.activation, c.spatial)}
	return s.cut, nil
}

func (s *source[R, M]) Value(_ interest.Cut, id locus.ID) (interest.Value, bool) {
	w := s.world
	i, ok := w.byID[id]
	if !ok {
		return interest.Value{}, false
	}
	cell := s.base + i
	seat := &w.seats[cell]
	var zero M
	if !w.values[cell].visible || seat.member == zero || seat.room != w.seats[s.base+s.actor].room {
		return interest.Value{}, false
	}
	return interest.Value{Key: w.entities[i].key, Version: w.values[cell].version, Data: w.bytes(cell)}, true
}

func (s *source[R, M]) Release(interest.Cut) {
	// End the borrow but retain the base for Next. Open replaces it on reset.
	s.prior = priorValue[M]{}
}

func (v *View[R, M]) checkRow(d Disclosure[M], i int) error {
	w := v.source.world
	cell := v.source.base + i
	current := &w.seats[i]
	if !w.values[w.entities[i].cell].visible || current.member != w.seats[cell].member || current.room != w.seats[v.source.actor].room {
		return interest.ErrDenied
	}
	d.Key, d.Member, d.Version = w.entities[i].key, w.seats[cell].member, w.values[cell].version
	return v.permit(d)
}

func (v *View[R, M]) admit(o interest.Offer) error {
	d := Disclosure[M]{Observer: v.member, Kind: o.Kind, Position: o.Position, Key: o.Key, Observation: o.Observation}
	var err error
	var i int
	switch o.Kind {
	case interest.Enter, interest.Update:
		i = v.source.world.index[o.Key]
		err = v.checkRow(d, i)
	case interest.Leave:
		old := &v.source.prior
		if old.key != o.Key {
			return interest.ErrSequence
		}
		d.Member, d.Version = old.member, old.version
		err = v.permit(d)
	case interest.Checkpoint:
		err = v.checkTargets(d, 0)
		if err == nil {
			err = v.permit(d)
		}
	default:
		err = v.permit(d)
	}
	if err != nil {
		// The in-memory sink can only accept the whole event.
		if iox.IsMore(err) {
			return interest.ErrInvalid
		}
		return err
	}
	if err := v.peer.Apply(o.Event); err != nil {
		return err
	}
	// Mirror only accepted edits. A checkpoint carries the same members
	// into the next revision, but none of their permissions.
	switch o.Kind {
	case interest.Enter:
		v.target.set(i, true)
	case interest.Leave:
		v.target.set(v.source.world.index[o.Key], false)
	case interest.Reset:
		clear(v.target.words)
	}
	return nil
}

func (v *View[R, M]) registered() bool {
	w := v.source.world
	return w != nil && w.views[v.slot] == v
}

// Step performs one bounded sender step. Only a checkpoint publishes data.
// On a terminal error close the view. Retry iox.ErrWouldBlock after progress.
func (v *View[R, M]) Step() error {
	if !v.registered() || v.source.world.entities[v.source.actor].view != v.slot {
		return interest.ErrClosed
	}
	err := v.sender.Step(v.admit)
	if err != nil && !iox.IsWouldBlock(err) {
		v.end()
	}
	return err
}

// Position is local to this View. Revision zero means no published image.
func (v *View[R, M]) Position() interest.Position {
	if !v.registered() {
		return interest.Position{}
	}
	return v.peer.Position()
}

// Lookup borrows read-only data until publication, reset or end.
func (v *View[R, M]) Lookup(key uint64) (uint64, []byte, bool) {
	if !v.registered() {
		return 0, nil, false
	}
	return v.peer.Lookup(key)
}

func (v *View[R, M]) end() {
	// A delayed Close may find a newer attachment on the same actor.
	e := &v.source.world.entities[v.source.actor]
	if e.view != v.slot {
		return
	}
	e.view = -1
	v.peer.End()
	v.target = targets{}
}

// Close stops disclosure. Retry on iox.ErrWouldBlock until cancellation finishes.
func (v *View[R, M]) Close() error {
	if v.sender == nil {
		return nil
	}
	if !v.registered() {
		return interest.ErrClosed
	}
	v.end()
	if err := v.sender.Close(); err != nil {
		return err
	}
	w, base := v.source.world, v.source.base
	clear(w.seats[base : base+len(w.entities)])
	w.views[v.slot] = nil
	w.free = w.free[:len(w.free)+1]
	w.free[len(w.free)-1] = v.slot
	*v = View[R, M]{}
	return nil
}
