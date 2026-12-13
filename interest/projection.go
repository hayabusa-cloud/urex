// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"hash/maphash"

	"code.hybscloud.com/locus"
)

// A previously visible entity is either in range or on the away chain.
// Its binding survives an exit and reentry between application cuts.
type bucket struct {
	inside, away int
}

type resident struct {
	id   locus.ID
	link int // Next spatial row, or the negative index of a previous binding.
}

func (s *Sender) bucket(id locus.ID) *bucket {
	return &s.buckets[maphash.Comparable(s.seed, id)%uint64(len(s.buckets))]
}

// A linked binding holds the spatial successor for its resident.
// All indexes are one-based. Zero ends either chain.
func (s *Sender) successor(r *resident) *int {
	if r.link < 0 {
		return &s.prev[-r.link-1].link
	}
	return &r.link
}

func (s *Sender) spatialLink(id locus.ID) (*bucket, *int) {
	b := s.bucket(id)
	p := &b.inside
	for *p != 0 {
		row := &s.inside[*p-1]
		if row.id == id {
			break
		}
		p = s.successor(row)
	}
	return b, p
}

func (s *Sender) move(id locus.ID, kind locus.Kind, limit int) error {
	b, p := s.spatialLink(id)
	switch {
	case kind == locus.Enter && *p == 0:
		if len(s.inside) == limit {
			return ErrLimit
		}
		// Append at the end of the spatial chain. A returning binding
		// trades its away link for the empty spatial successor.
		r := resident{id: id}
		for q := &b.away; *q != 0; {
			m := &s.prev[*q-1]
			if m.id == id {
				r.link = -*q
				*q = m.link
				m.link = 0
				break
			}
			q = &m.link
		}
		s.inside = s.inside[:len(s.inside)+1]
		*p = len(s.inside)
		s.inside[*p-1] = r
	case kind == locus.Exit && *p != 0:
		i, last := *p, len(s.inside)
		r := &s.inside[i-1]
		*p = *s.successor(r)
		if r.link < 0 {
			s.prev[-r.link-1].link = b.away
			b.away = -r.link
		}
		if i != last {
			// Unlink first. Both rows can belong to the same chain.
			moved := s.inside[last-1]
			_, link := s.spatialLink(moved.id)
			*link = i
			s.inside[i-1] = moved
		}
		s.inside[last-1] = resident{}
		s.inside = s.inside[:last-1]
	default:
		return ErrSequence
	}
	return nil
}

type name struct {
	key   uint64
	child [2]int
}

type member struct {
	id   locus.ID
	link int // Spatial or away successor. Negative marks a detached branch during removals.
	name
	version, observation uint64
}

// Geometry is fixed through admission. A projection can refer to its
// spatial row until the value is accepted, even across a partial offer.
type projected struct {
	name
	version, observation uint64
	slot                 int
	kind                 Kind // Zero when the prior observation supplies the value.
	data                 []byte
}

// The tree reserves names, including those of pending departures. Positive
// links name previous rows, negative links name new arrivals. Each edge
// fixes one more bit of the key. No extra nodes are needed for overlap.
func (s *Sender) keyLink(key uint64) *int {
	p := &s.names
	for bits := key; *p != 0; bits >>= 1 {
		var row *name
		if i := *p; i > 0 {
			row = &s.prev[i-1].name
		} else {
			row = &s.next[-i-1].name
		}
		if row.key == key {
			break
		}
		p = &row.child[bits&1]
	}
	return p
}

// Parents precede children in visible order. Follow an outside key to
// the first link leaving the prefix. Clearing it cuts only suffix nodes.
// Insertion also replaces any temporary reservation there.
func (s *Sender) suffixLink(key uint64, n int) *int {
	prefix := s.prev[:n]
	p := &s.names
	for bits := key; *p > 0 && *p <= len(prefix); bits >>= 1 {
		p = &prefix[*p-1].child[bits&1]
	}
	return p
}

// A positive child is a later old row. Capture has detached its
// resident, if any, so its successor is idle until the row is cleared.
func (s *Sender) markDetached(child int) {
	if child > 0 {
		s.prev[child-1].link = -1
	}
}

// Only prefix updates still have a binding. Each other visit extends
// the retained order by one, including a survivor with no edit.
func (s *Sender) retain(m *projected) {
	r := &s.inside[m.slot]
	if r.link < 0 {
		s.prev[-r.link-1].version = m.version
		return
	}
	i := len(s.prev)
	link := s.suffixLink(m.key, i)
	s.prev = s.prev[:i+1]
	row := &s.prev[i]
	row.id, row.link, row.name = r.id, r.link, name{key: m.key}
	row.version, row.observation = m.version, m.observation
	r.link = -(i + 1)
	*link = i + 1
}
