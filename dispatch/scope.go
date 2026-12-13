// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch

import (
	"math/bits"
	"slices"
)

// A nonnegative start names a range in the guard array. A negative
// start encodes the index of the link that supplies the earlier checks.
type guardSpan struct{ start, end int }

type guardLink struct {
	parent guardSpan
	start  int
}

// Only linked paths or packed keys need this descriptor.
type guardBranches struct {
	links []guardLink
	keys  []uint64
	mask  uint64
	shift uint // Each key takes 1 << shift bits.
}

// Power-of-two widths keep every key inside one word.
func (b *guardBranches) lane(i int) (int, uint) {
	return i >> (6 - b.shift), (uint(i) << b.shift) & 63
}

func (b *guardBranches) key(i int) int {
	word, offset := b.lane(i)
	return int((b.keys[word] >> offset) & b.mask)
}

type scope struct {
	head int // Innermost middleware layer.
	last int // Nearest group with guards below the common path.
	next int // Child stored immediately after this group's guards.
	rank int // Link depth during planning, then one-based endpoint number.
	span guardSpan
}

// One child can follow its parent without a link. Prefer the child with
// the highest rank. If two children tie for highest, one must pay for a
// link, so the parent's rank rises by one.
func (v *vocabulary[C, B, R]) planLinks(scopes []scope) int {
	links := 0
	for _, g := range slices.Backward(v.groups[v.common:]) {
		parent := scopes[g.parent.id].last
		if len(g.guards) == 0 || parent == 0 {
			continue
		}
		p := &scopes[parent]
		rank := scopes[g.id].rank
		if p.next != 0 {
			links++
		}
		if p.next == 0 || rank > scopes[p.next].rank {
			p.next, p.rank = g.id, rank
		} else {
			p.rank = max(p.rank, rank+1)
		}
	}
	return links
}

// Write each declaration once. The parent of a new block already has
// its endpoint, even when siblings and descendants were interleaved.
func (v *vocabulary[C, B, R]) freezeGuards(t *Table[C, B, R], scopes []scope, total int, slots []int) {
	if total == 0 {
		return
	}
	t.guards = make([]guard[C, B], total)
	at := 0
	for _, g := range v.groups[:v.common] {
		at += copy(t.guards[at:], g.guards)
	}
	t.common = at
	if at == total {
		return
	}
	if n := v.planLinks(scopes); n != 0 {
		t.branches = &guardBranches{links: make([]guardLink, 0, n)}
	}
	blocks := 0
	for _, g := range v.groups[v.common:] {
		if len(g.guards) == 0 || scopes[g.id].span.end != 0 {
			continue
		}
		blocks++
		start := at
		if parent := scopes[g.parent.id].last; parent != 0 {
			b := t.branches
			start = ^len(b.links)
			b.links = append(b.links, guardLink{scopes[parent].span, at})
		}
		for id := g.id; id != 0; id = scopes[id].next {
			at += copy(t.guards[at:], v.groups[id-1].guards)
			scopes[id].span = guardSpan{start, at}
			scopes[id].rank = 0
		}
	}

	// Every block ends at a different guarded leaf, and at least one
	// action ends there. One block per slot rules out sharing.
	if blocks < len(slots) && v.packGuardKeys(t, scopes, slots) {
		return
	}
	t.local = make([]guardSpan, len(slots))
	for i, d := range v.actions {
		t.local[slots[i]-1] = scopes[scopes[d.group].last].span
	}
}

// Two actions have the same local declaration sequence exactly when
// they end at the same guarded group. Count only endpoints in use,
// including zero when some action has no local checks.
func (v *vocabulary[C, B, R]) packGuardKeys(t *Table[C, B, R], scopes []scope, slots []int) bool {
	count := 0
	for _, d := range v.actions {
		end := &scopes[scopes[d.group].last]
		if end.rank == 0 {
			count++
			end.rank = count
		}
	}

	// Local checks imply at least two endpoints. Otherwise their last
	// group would already be on the common path.
	width := bits.Len(uint(count - 1))
	shift := uint(bits.Len(uint(width - 1)))
	words := ((len(slots) - 1) >> (6 - shift)) + 1
	cost := words
	if t.branches == nil {
		cost += 8 // Eight 64-bit words for the descriptor.
	}
	if cost >= 2*(len(slots)-count) {
		return false
	}
	if t.branches == nil {
		t.branches = &guardBranches{}
	}
	b := t.branches
	b.shift = shift
	b.mask = (uint64(1) << (1 << shift)) - 1
	b.keys = make([]uint64, words)
	t.local = make([]guardSpan, 0, count)
	for i, d := range v.actions {
		end := &scopes[scopes[d.group].last]
		key := end.rank - 1
		// Keys were assigned in first-use order.
		if key == len(t.local) {
			t.local = append(t.local, end.span)
		}
		word, offset := b.lane(slots[i] - 1)
		b.keys[word] |= uint64(key) << offset
	}
	return true
}

func (v *vocabulary[C, B, R]) buildActions(t *Table[C, B, R], slots []int) error {
	// Constructors run inside out, once per action. Save each group's
	// append-only list at its current length and link to the outer group.
	// Zero ends the chain. Every other link names an earlier layer.
	type layer struct {
		outer int
		wraps []Middleware[C, B, R]
	}
	var layers []layer
	total := 0
	scopes := make([]scope, len(v.groups)+1)
	for _, g := range v.groups {
		s := &scopes[g.id]
		if g.parent != nil {
			p := &scopes[g.parent.id]
			s.head, s.last = p.head, p.last
		}
		total += len(g.guards)
		if g.id > v.common && len(g.guards) != 0 {
			s.last = g.id
		}
		if len(g.wraps) != 0 {
			layers = append(layers, layer{s.head, g.wraps})
			s.head = len(layers)
		}
	}
	v.freezeGuards(t, scopes, total, slots)

	// Only aliases share a constructed handler.
	t.actions = make([]Handler[C, B, R], len(v.actions))
	for i, d := range v.actions {
		s := &scopes[d.group]
		run := d.handler
		for head := s.head; head != 0; {
			l := &layers[head-1]
			for _, w := range slices.Backward(l.wraps) {
				run = w(run)
				if run == nil {
					return ErrRoutes
				}
			}
			head = l.outer
		}
		t.actions[slots[i]-1] = run
	}
	return nil
}
