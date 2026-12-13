// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

type entry struct {
	key, observation uint64
	child            [2]int // One-based links. A free row uses child[0] for the next free row.
	span             int    // Twice the length plus the bank. Two strides fit in an int.
}

func (e *entry) length() int { return e.span >> 1 }
func (e *entry) bank() int   { return e.span & 1 }

// Both roots use the same slots. A change can affect just a link, so
// preserve the whole descriptor on the first write of a cut.
type receiverRow struct {
	current, before entry
	revision        uint64
}

func (s *receiverRow) at(revision uint64) *entry {
	if s.revision > revision {
		return &s.before
	}
	return &s.current
}

func (r *Receiver) edit(i int) *receiverRow {
	s := &r.rows[i-1]
	if s.revision != r.pendingRevision {
		s.before, s.revision = s.current, r.pendingRevision
	}
	return s
}

// Each descent fixes one more low bit. At depth 64 the only possible
// resident is the exact key. A miss identifies its vacant incoming link.
func (r *Receiver) find(root int, revision, key uint64) (i, parent, side int) {
	i = root
	for bits := key; i != 0; bits >>= 1 {
		e := r.rows[i-1].at(revision)
		if e.key == key {
			break
		}
		parent, side = i, int(bits&1)
		i = e.child[side]
	}
	return
}

func (r *Receiver) link(parent, side, i int) {
	if parent == 0 {
		r.staged = i
	} else {
		r.edit(parent).current.child[side] = i
	}
}

func (r *Receiver) insert(parent, side int) int {
	i := r.free
	if i != 0 {
		e := &r.edit(i).current
		r.free, *e = e.child[0], entry{}
	} else {
		if len(r.rows) == cap(r.rows) {
			return 0
		}
		i = len(r.rows) + 1
		r.rows = r.rows[:i]
		// Reset can abandon this very revision. No links survive reuse.
		r.rows[i-1] = receiverRow{revision: r.pendingRevision}
	}
	r.link(parent, side, i)
	return i
}

// Detach a descendant leaf and promote it in place of i. It already
// matches the path to i. The leaf keeps its payload in the same slot.
func (r *Receiver) remove(i, parent, side int) {
	leaf, prev, edge := i, 0, 0
	for {
		children := r.rows[leaf-1].current.child
		if children == [2]int{} {
			break
		}
		prev, edge = leaf, 0
		if children[0] == 0 {
			edge = 1
		}
		leaf = children[edge]
	}
	e := &r.edit(i).current
	if leaf == i {
		r.link(parent, side, 0)
	} else {
		r.link(prev, edge, 0)
		r.edit(leaf).current.child = e.child
		r.link(parent, side, leaf)
	}
	*e = entry{child: [2]int{r.free}}
	r.free = i
}
