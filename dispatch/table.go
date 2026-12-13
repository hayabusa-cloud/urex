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

type action[C, B, R any] struct {
	guard cove.ReqExpr[C]
	run   Handler[C, B, R]
}

// Table fixes name resolution and guard order. Its stateful actions belong to one owner.
type Table[C, B, R any] struct {
	limits      Limits
	codes       *codeIndex
	paths       []string
	pathAliases *pathAliases
	actions     []action[C, B, R]
}

// Build validates the vocabulary and freezes group requirements and middleware
// before running constructors. Each action gets its own chain in declaration
// order. Build only from the root.
func (r *Routes[C, B, R]) Build() (*Table[C, B, R], error) {
	if r == nil || r.root != r || r.invalid || r.limits.PathBytes < 0 || r.limits.Depth < 0 || (r.limits.PathBytes == 0) != (r.limits.Depth == 0) {
		return nil, ErrRoutes
	}
	type scope struct {
		guard cove.ReqExpr[C]
		wraps []Middleware[C, B, R]
	}
	t := &Table[C, B, R]{limits: r.limits}
	scopes := make(map[*Routes[C, B, R]]scope)
	var branch []*Routes[C, B, R]
	var hasCodes bool
	var paths []literal
	for i, d := range r.actions {
		if d.group.root != r || d.handler == nil || len(d.names) == 0 {
			return nil, ErrRoutes
		}
		levels := d.group.level + 1
		branch = slices.Grow(branch[:0], levels)[:levels]
		for g := d.group; g != nil; g = g.parent {
			branch[g.level] = g
		}
		for _, n := range d.names {
			if !r.permits(n, branch) {
				return nil, ErrRoutes
			}
			switch n.kind {
			case codeKind:
				hasCodes = true
			case pathKind:
				paths = append(paths, literal{n.path, i})
			}
		}
		if _, seen := scopes[d.group]; !seen {
			var guards []cove.ReqExpr[C]
			var wraps []Middleware[C, B, R]
			for _, g := range branch {
				guards = append(guards, g.guards...)
				wraps = append(wraps, g.wraps...)
			}
			scopes[d.group] = scope{cove.ExprAll(guards...), wraps}
		}
	}
	slots := make([]int, len(r.actions))
	var numeric int
	var err error
	if hasCodes {
		t.codes, numeric, err = r.indexCodes(slots)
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
	// Aliases share the constructed handler. Sibling actions share only
	// their group's description, even when they use the same function.
	t.actions = make([]action[C, B, R], len(r.actions))
	for i, d := range r.actions {
		s := scopes[d.group]
		run := d.handler
		for _, w := range slices.Backward(s.wraps) {
			run = w(run)
			if run == nil {
				return nil, ErrRoutes
			}
		}
		t.actions[slots[i]-1] = action[C, B, R]{s.guard, run}
	}
	return t, nil
}

// ValidName reports whether n satisfies the table's grammar, including its
// path limits. It neither looks up the action nor runs application code.
func (t *Table[C, B, R]) ValidName(n Name) bool {
	return n.kind == codeKind || n.kind == pathKind && t.limits.valid(n.path)
}

// Apply resolves an exact name and checks the incoming context once before
// entering the middleware chain. Hit means the chain returned a value, even
// if a wrapper skipped the handler. Publish a returned intent outside the chain.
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
	a := &t.actions[slot-1]
	if !cove.NeedExpr(v.Ctx, a.guard) {
		return zero, Denied
	}
	return a.run(v), Hit
}
