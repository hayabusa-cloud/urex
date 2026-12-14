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

// Low slot bits alone need no descriptor. Otherwise retain the links,
// the field to read from the slot, or the packed keys.
type guardBranches struct {
	links []guardLink
	keys  []uint64
	mask  uint64
	shift uint // First slot bit, or log2 of the packed lane width.
}

// Power-of-two widths keep every key inside one word.
func (b *guardBranches) lane(i int) (int, uint) {
	return i >> (6 - b.shift), (uint(i) << b.shift) & 63
}

type scope struct {
	head int // Innermost middleware layer.
	last int // Nearest group with guards below the common path.
	next int // Adjacent child during placement, then next used endpoint.
	rank int // Link depth, then representative slot, then packed key.
	span guardSpan
}

// Groups through base share the common middleware and have no local
// checks. This includes empty branches before the first local declaration.
// Keep the cutoff fixed even if a constructor registers another branch.
type scopePlan struct {
	base   int
	shared scope
	local  []scope
}

func (p *scopePlan) at(id int) *scope {
	if id <= p.base {
		return &p.shared
	}
	return &p.local[id-p.base-1]
}

func (p *scopePlan) endpoint(group int) *scope {
	return p.at(p.at(group).last)
}

// Return the common length of the private tails, or zero when they
// differ. A shorter row would leave a distinct path for every action.
func (v *vocabulary[C, B, R]) privateWidth(plan *scopePlan, checks, longest int) int {
	// Each local declaration serves at least one action. Their count
	// reaches actions × longest only if every path is full and no two
	// share a declaration. Division avoids overflow in the test.
	actions := len(v.actions)
	if checks/actions == longest {
		return longest
	}
	if checks < actions || len(plan.local) < actions {
		return 0 // Each private tail needs at least one guarded group.
	}

	// Reuse the depth field to count guarded children and actions
	// ending here. Parents precede children, even across empty groups.
	for _, g := range v.groups[plan.base:] {
		if len(g.guards) != 0 {
			plan.at(g.id).span.start = 0
			if parent := plan.at(g.parent.id).last; parent != 0 {
				plan.at(parent).span.start++
			}
		}
	}
	for _, d := range v.actions {
		id := plan.at(d.group).last
		if id == 0 {
			return 0
		}
		plan.at(id).span.start++
	}
	// Each exit leads to at least one action. Up to the first fork
	// every group belongs to this action alone. The walks are disjoint.
	width := 0
	for _, d := range v.actions {
		n := 0
		for id := plan.at(d.group).last; id != 0 && plan.at(id).span.start == 1; {
			g := v.groups[id-1]
			n += len(g.guards)
			id = plan.at(g.parent.id).last
		}
		if n == 0 || width != 0 && n != width {
			return 0
		}
		width = n
	}
	return width
}

// One child can follow its parent without a link. Prefer the child with
// the highest rank. If two children tie for highest, one must pay for a
// link, so the parent's rank rises by one.
func (v *vocabulary[C, B, R]) planLinks(plan *scopePlan) int {
	links := 0
	for _, g := range slices.Backward(v.groups[plan.base:]) {
		parent := plan.at(g.parent.id).last
		if len(g.guards) == 0 || plan.at(g.id).span.end != 0 || parent == 0 {
			continue
		}
		p := plan.at(parent)
		rank := plan.at(g.id).rank
		if p.next != 0 {
			links++
		}
		if p.next == 0 || rank > plan.at(p.next).rank {
			p.next, p.rank = g.id, rank
		} else {
			p.rank = max(p.rank, rank+1)
		}
	}
	return links
}

// Write each declaration once. The parent of a new block already has
// its endpoint, even when siblings and descendants were interleaved.
func (v *vocabulary[C, B, R]) freezeGuards(t *Table[C, B, R], plan *scopePlan, total, longest int, slots []int) {
	if total == 0 {
		return
	}
	guards := make([]guard[C, B], total)
	at := 0
	for _, g := range v.groups[:v.common] {
		at += copy(guards[at:], g.guards)
	}
	t.common = guards[:at]
	if at == total {
		return
	}

	t.stride = v.privateWidth(plan, total-at, longest)
	if t.stride != 0 {
		for i, d := range v.actions {
			// Fill backwards, then index only the remaining prefix.
			end := at + slots[i]*t.stride
			begin := end - t.stride
			id := plan.at(d.group).last
			for end > begin {
				g := v.groups[id-1]
				start := end - len(g.guards)
				copy(guards[start:end], g.guards)
				plan.at(id).span.end = end // Omit this group from link planning.
				end = start
				id = plan.at(g.parent.id).last
			}
			plan.at(d.group).last = id
		}
		at += len(slots) * t.stride
		if at == total {
			return
		}
	}
	if n := v.planLinks(plan); n != 0 {
		t.branches = &guardBranches{links: make([]guardLink, 0, n)}
	}
	blocks := 0
	for _, g := range v.groups[plan.base:] {
		if len(g.guards) == 0 || plan.at(g.id).span.end != 0 {
			continue
		}
		blocks++
		start := at
		if parent := plan.at(g.parent.id).last; parent != 0 {
			b := t.branches
			start = ^len(b.links)
			b.links = append(b.links, guardLink{plan.at(parent).span, at})
		}
		for id := g.id; id != 0; id = plan.at(id).next {
			at += copy(guards[at:], v.groups[id-1].guards)
			plan.at(id).span = guardSpan{start, at}
			plan.at(id).rank = 0
		}
	}

	// Every block ends at a different remaining leaf, and at least
	// one action uses that endpoint. One block per slot rules out sharing.
	if blocks < len(slots) && v.indexGuards(t, plan, slots) {
		return
	}
	t.local = make([]guardSpan, len(slots))
	for i, d := range v.actions {
		t.local[slots[i]-1] = plan.endpoint(d.group).span
	}
}

// A slot field identifies K paths if it is constant on each path and
// reaches at least K values. Its first bit must be the lowest clear bit
// of vary. Every lower bit varies within the block containing slot zero.
// If that field fails, pack one power-of-two lane per slot.
func guardKeyLayout(slots, paths int, vary uint64) (shift uint, mask uint64, words int) {
	width := bits.Len(uint(paths - 1))
	shift = uint(bits.TrailingZeros64(^vary))
	mask = uint64(1)<<width - 1
	if vary>>shift&mask == 0 && (slots-1)>>shift >= paths-1 {
		return shift, mask, 0
	}
	shift = uint(bits.Len(uint(width - 1)))
	return shift, uint64(1)<<(1<<shift) - 1, ((slots - 1) >> (6 - shift)) + 1
}

// Two actions have the same local declaration sequence exactly when
// they end at the same guarded group. Count only endpoints in use,
// including zero when some action has no local checks.
func (v *vocabulary[C, B, R]) indexGuards(t *Table[C, B, R], plan *scopePlan, slots []int) bool {
	count, head := 0, -1
	var vary uint64
	for i, d := range v.actions {
		id := plan.at(d.group).last
		end := plan.at(id)
		if end.rank == 0 {
			count++
			end.rank = slots[i]
			end.next, head = head, id
		} else {
			vary |= uint64((end.rank - 1) ^ (slots[i] - 1))
		}
	}

	// Local checks imply at least two endpoints. Otherwise their last
	// group would already be on the common path.
	shift, mask, words := guardKeyLayout(len(slots), count, vary)

	// At shift zero with more slots than endpoints the entire field
	// occurs, so the span count itself determines the mask.
	cost := words
	addDescriptor := t.branches == nil && (words != 0 || shift != 0)
	if addDescriptor {
		cost += 8 // Eight 64-bit words for the descriptor.
	}
	if cost >= 2*(len(slots)-count) {
		return false
	}
	if addDescriptor {
		t.branches = &guardBranches{}
	}
	b := t.branches
	if b != nil {
		b.shift, b.mask = shift, mask
	}
	// Visit each endpoint once. With a slot field this finishes the
	// index without another pass over the actions.
	t.local = make([]guardSpan, count)
	for id := head; id >= 0; id = plan.at(id).next {
		end := plan.at(id)
		if words == 0 {
			t.local[(uint64(end.rank-1)>>shift)&mask] = end.span
		} else {
			count--
			t.local[count] = end.span
			end.rank = count
		}
	}
	if words == 0 {
		return true
	}
	b.keys = make([]uint64, words)
	for i, d := range v.actions {
		key := plan.endpoint(d.group).rank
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
	total, longest := 0, 0
	plan := scopePlan{base: len(v.groups)}
	for _, g := range v.groups {
		s := &plan.shared
		if g.id > v.common {
			if plan.local == nil {
				if len(g.guards) == 0 && len(g.wraps) == 0 {
					continue
				}
				plan.base = g.id - 1
				plan.local = make([]scope, len(v.groups)-plan.base)
			}
			s = plan.at(g.id)
			p := plan.at(g.parent.id)
			s.head, s.last = p.head, p.last
		}
		total += len(g.guards)
		if g.id > v.common && len(g.guards) != 0 {
			// Until placement, start holds the local path length.
			s.span.start = plan.at(s.last).span.start + len(g.guards)
			longest = max(longest, s.span.start)
			s.last = g.id
		}
		if len(g.wraps) != 0 {
			layers = append(layers, layer{s.head, g.wraps})
			s.head = len(layers)
		}
	}
	v.freezeGuards(t, &plan, total, longest, slots)

	// Only aliases share a constructed handler.
	t.actions = make([]Handler[C, B, R], len(v.actions))
	for i, d := range v.actions {
		s := plan.at(d.group)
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
