// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import (
	"fmt"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex/interest"
)

type replayRow struct {
	member  int
	x       int32
	visible bool
	data    byte
}

func (r replayRow) shown() bool {
	return r.member != 0 && r.visible && -2 <= r.x && r.x <= 2
}

type replayImage [3]replayRow

// Membership and policy are checked now. Geometry belongs to the image
// being replayed. Named removals and markers are always permitted here.
func (image replayImage) permitted(head replayImage) bool {
	for i, r := range image {
		if r.shown() && (!head[i].visible || r.member != head[i].member) {
			return false
		}
	}
	return true
}

type replayChange struct {
	key  int
	kind string
}

func (c replayChange) apply(w *World[int, int], image *replayImage, step int) error {
	key := uint64(c.key)
	r := &image[c.key-1]
	switch c.kind {
	case "seat":
		if r.member == 0 {
			r.member = 10 + step
			return w.Seat(key, 1, r.member)
		}
		_, err := w.Leave(key, r.member)
		r.member = 0
		return err
	case "move":
		if r.x == 1 {
			r.x = 10
		} else {
			r.x = 1
		}
	case "policy":
		r.visible = !r.visible
	case "value":
		// Keep geometry and policy.
	default:
		return interest.ErrInvalid
	}
	r.data = byte(10 + step)
	return w.Update(actor(key, r.x, r.visible, r.data))
}

// Pause at each possible nonterminal cursor. Keep complete snapshots
// independently of the undo ring, spatial watch and staged receiver.
// For actor 3, move/value/seat and value/move/seat end at the same head.
// From the initial cursor only the second trace can publish once before reset.
func TestMovingReplay(t *testing.T) {
	changes := []replayChange{
		{2, "move"}, {2, "policy"}, {2, "seat"}, {2, "value"},
		{3, "move"}, {3, "policy"}, {3, "seat"}, {3, "value"},
	}
	for _, a := range changes {
		t.Run(fmt.Sprintf("%d-%s", a.key, a.kind), func(t *testing.T) {
			for _, b := range changes {
				for _, c := range changes {
					for pause := range 3 {
						checkReplay(t, [3]replayChange{a, b, c}, pause)
					}
				}
			}
		})
	}
}

func checkReplay(t *testing.T, trace [3]replayChange, pause int) {
	w := world(t, Config{len(trace), 1, 1, 1})
	v := attach(t, w, 1, allow)
	start := w.Revision()
	var images [len(trace) + 1]replayImage
	images[0] = replayImage{{1, 0, true, 1}, {2, 1, true, 2}, {3, 10, true, 3}}
	var published replayImage
	var seen [3]uint64
	var highest uint64
	pos := interest.Position{Generation: 1}
	advance := func(want interest.Position, next replayImage) {
		for range 128 {
			if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
				t.Fatal(trace, pause, pos, err)
			}
			if got := v.Position(); got != pos {
				if got != want {
					t.Fatal(trace, pause, "position", got, "want", want)
				}
				if got.Generation != pos.Generation {
					highest = 0
				}
				pos, published = got, next
			}
			// A partial edit must leave the previous publication intact.
			last := highest
			for i, r := range published {
				id, data, ok := v.Lookup(uint64(i + 1))
				if ok != r.shown() || ok && (len(data) != 1 || data[0] != r.data) {
					t.Fatal(trace, pause, pos, i+1, ok, data, "want", r)
				}
				if ok && (seen[i] != 0 && id != seen[i] || seen[i] == 0 && id <= last) {
					t.Fatal(trace, pause, pos, i+1, "observation", seen[i], id, last)
				}
				seen[i] = id
				highest = max(highest, id)
			}
			if pos == want {
				return
			}
		}
		t.Fatal(trace, pause, "stalled", pos, want)
	}
	publish := func(i int) {
		advance(interest.Position{Generation: 1, Revision: start + uint64(i)}, images[i])
	}
	publish(0)
	for i, c := range trace {
		images[i+1] = images[i]
		if err := c.apply(w, &images[i+1], i+1); err != nil {
			t.Fatal(trace, pause, i, err)
		}
		if i < pause {
			publish(i + 1)
		}
	}
	head := images[len(trace)]
	for i := pause + 1; i < len(images); i++ {
		if !images[i].permitted(head) {
			advance(interest.Position{Generation: 2}, replayImage{})
			advance(interest.Position{Generation: 2, Revision: start + uint64(len(trace))}, head)
			return
		}
		publish(i)
	}
}
