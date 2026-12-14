// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch

import (
	"slices"

	"code.hybscloud.com/cove"
)

// Status describes selection. Only Hit carries a handler result.
type Status uint8

const (
	Invalid Status = iota
	Miss
	Denied
	Hit
)

// Table fixes name resolution and guard order. Its stateful actions belong to one owner.
type Table[C, B, R any] struct {
	limits      Limits
	codes       *codeIndex
	paths       []string
	pathAliases *pathAliases
	actions     []Handler[C, B, R]
	common      []guard[C, B] // Local checks follow the prefix up to capacity.
	stride      int           // Private trailing checks per slot, stored after common.
	local       []guardSpan   // Remaining paths, indexed by slot, slot field or packed key.
	branches    *guardBranches
}

// Build validates the vocabulary and freezes the declarations before running
// constructors. It constructs one chain per action in declaration order.
// Declarations added by constructors take effect on later builds.
// Build only from the root.
func (r *Routes[C, B, R]) Build() (*Table[C, B, R], error) {
	if r == nil || r.tree == nil || r != &r.tree.root {
		return nil, ErrRoutes
	}
	v := r.tree
	if v.invalid || v.limits.PathBytes < 0 || v.limits.Depth < 0 || (v.limits.PathBytes == 0) != (v.limits.Depth == 0) {
		return nil, ErrRoutes
	}
	t := &Table[C, B, R]{limits: v.limits}
	owners := reservations[C, B, R]{vocabulary: v}
	var hasCodes bool
	var paths []literal
	for i, d := range v.actions {
		if d.handler == nil || len(d.names) == 0 {
			return nil, ErrRoutes
		}
		for _, n := range d.names {
			if !owners.permits(n, d.group) {
				return nil, ErrRoutes
			}
			switch n.kind {
			case codeKind:
				hasCodes = true
			case pathKind:
				paths = append(paths, literal{n.path, i})
			}
		}
	}
	slots := make([]int, len(v.actions))
	var numeric int
	var err error
	if hasCodes {
		t.codes, numeric, err = v.indexCodes(slots)
		if err != nil {
			return nil, err
		}
	}
	if len(paths) != 0 {
		t.paths, t.pathAliases, err = indexPaths(paths, slots, numeric)
		if err != nil {
			return nil, err
		}
	}
	if err := v.buildActions(t, slots); err != nil {
		return nil, err
	}
	return t, nil
}

// ValidName reports whether n satisfies the table's grammar, including its
// path limits. It neither looks up the action nor runs application code.
func (t *Table[C, B, R]) ValidName(n Name) bool {
	return n.kind == codeKind || n.kind == pathKind && t.limits.valid(n.path)
}

// Apply resolves an exact name, then checks [Routes.Require] and
// [Routes.RequireView] once on entry, from root to group in declaration order.
// The first failed guard returns Denied before any middleware runs.
// Hit means the chain returned a value, even if a wrapper skipped the handler.
// Publish a returned intent outside the chain.
func (t *Table[C, B, R]) Apply(n Name, v cove.View[C, B]) (R, Status) {
	var zero R
	var slot int
	switch n.kind {
	case codeKind:
		c := t.codes
		if c == nil {
			return zero, Miss
		}
		p := c.pages[n.code>>8]
		var pair *codePair
		if p.kind == codeSplit {
			pair = &c.aliases.pairs[p.base]
			p = pair.direct
		}
		lo := byte(n.code)
		switch p.kind {
		case codeWindow:
			slot = p.window(lo) + 1
		case codeRank:
			slot = c.bitmaps[p.base].rank(lo) + 1
		}
		if slot == 0 && pair != nil {
			if i := pair.aliases.position(c.aliases.bitmaps, lo); i >= 0 {
				slot = int(c.aliases.targets[i])
			}
		}
	case pathKind:
		if !t.limits.bounded(n.path) {
			return zero, Invalid
		}
		// Build checked every literal under these limits. Exact equality
		// proves validity, so only a miss needs a segment scan.
		i, found := slices.BinarySearch(t.paths, n.path)
		if !found {
			if !t.limits.validSegments(n.path) {
				return zero, Invalid
			}
			return zero, Miss
		}
		if t.pathAliases == nil {
			slot = len(t.actions) - len(t.paths) + i + 1
		} else {
			slot = t.pathAliases.slot(i)
		}
	default:
		return zero, Invalid
	}
	if slot == 0 {
		return zero, Miss
	}
	// Only a resolved name can observe a guard. A refusal in the shared
	// prefix also skips the lookup of the action's remaining checks.
	if len(t.common) != 0 && !checkGuards(t.common, &v) {
		return zero, Denied
	}
	if len(t.common) < cap(t.common) {
		if len(t.local) != 0 && !t.admit(t.local[t.guardKey(slot-1)], &v) {
			return zero, Denied
		}
		if t.stride != 0 {
			end := len(t.common) + slot*t.stride
			if !checkGuards(t.common[end-t.stride:end:end], &v) {
				return zero, Denied
			}
		}
	}
	return t.actions[slot-1](v), Hit
}

func (t *Table[C, B, R]) guardKey(i int) int {
	if len(t.local) == len(t.actions) {
		return i
	}
	b := t.branches
	if b == nil {
		return i & (len(t.local) - 1)
	}
	if b.keys == nil {
		return int((uint64(i) >> b.shift) & b.mask)
	}
	word, offset := b.lane(i)
	return int((b.keys[word] >> offset) & b.mask)
}

// Each link drops the remaining rank by at least one on the way down
// the tree. A path with h links requires at least 2^h guarded leaves.
func (t *Table[C, B, R]) admit(s guardSpan, v *cove.View[C, B]) bool {
	if s.start < 0 {
		link := &t.branches.links[^s.start]
		if !t.admit(link.parent, v) {
			return false
		}
		s.start = link.start
	}
	return checkGuards(t.common[s.start:s.end:s.end], v)
}

// Keep the by-value calls outside the recursion. A large view needs
// argument space only while a block is being checked.
func checkGuards[C, B any](checks []guard[C, B], v *cove.View[C, B]) bool {
	for i := range checks {
		g := &checks[i]
		var ok bool
		if g.view != nil {
			ok = cove.NeedExpr(*v, *g.view)
		} else {
			ok = cove.NeedExpr(v.Ctx, g.context)
		}
		if !ok {
			return false
		}
	}
	return true
}
