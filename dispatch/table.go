// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch

import (
	"slices"
	"sort"
	"strings"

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
type literal struct {
	path string
	slot int
}
type page [256]int

// Table fixes name resolution and guard order. Its stateful actions belong to one owner.
type Table[C, B, R any] struct {
	limits  Limits
	codes   *[256]*page
	paths   []literal
	actions []action[C, B, R]
}

// Build validates the entire vocabulary before running constructors. Each
// declaration gets one chain in declaration order. Build only from the root.
func (r *Routes[C, B, R]) Build() (*Table[C, B, R], error) {
	if r == nil || r.root != r || r.invalid || r.limits.PathBytes < 0 || r.limits.Depth < 0 || (r.limits.PathBytes == 0) != (r.limits.Depth == 0) {
		return nil, ErrRoutes
	}
	t := &Table[C, B, R]{limits: r.limits, actions: make([]action[C, B, R], len(r.actions))}
	paths := make(map[string]int)
	chains := make([][]Middleware[C, B, R], len(r.actions))
	var branch []*Routes[C, B, R]
	for i, d := range r.actions {
		if d.group.root != r || d.handler == nil || len(d.names) == 0 {
			return nil, ErrRoutes
		}
		levels := d.group.level + 1
		branch = slices.Grow(branch[:0], levels)[:levels]
		for g := d.group; g != nil; g = g.parent {
			branch[g.level] = g
		}
		slot := i + 1
		for _, n := range d.names {
			if !r.permits(n, branch) {
				return nil, ErrRoutes
			}
			switch n.kind {
			case 1:
				if t.codes == nil {
					t.codes = new([256]*page)
				}
				hi, lo := n.code>>8, byte(n.code)
				if t.codes[hi] == nil {
					t.codes[hi] = new(page)
				}
				entry := &t.codes[hi][lo]
				if *entry != 0 && *entry != slot {
					return nil, ErrRoutes
				}
				*entry = slot
			case 2:
				if prior, ok := paths[n.path]; ok {
					if prior != slot {
						return nil, ErrRoutes
					}
					continue
				}
				paths[n.path] = slot
				t.paths = append(t.paths, literal{n.path, slot})
			}
		}
		var guards []cove.ReqExpr[C]
		for _, g := range branch {
			guards = append(guards, g.guards...)
			chains[i] = append(chains[i], g.wraps...)
		}
		t.actions[i] = action[C, B, R]{cove.ExprAll(guards...), d.handler}
	}
	slices.SortFunc(t.paths, func(a, b literal) int { return strings.Compare(a.path, b.path) })
	for i, chain := range chains {
		for _, w := range slices.Backward(chain) {
			a := &t.actions[i]
			a.run = w(a.run)
			if a.run == nil {
				return nil, ErrRoutes
			}
		}
	}
	return t, nil
}

// Apply resolves an exact name and checks the current view before delegation.
// Prefixes never dispatch. Publish a returned intent outside the chain.
func (t *Table[C, B, R]) Apply(n Name, v cove.View[C, B]) (R, Status) {
	var zero R
	var slot int
	switch n.kind {
	case 1:
		if t.codes != nil {
			if p := t.codes[n.code>>8]; p != nil {
				slot = p[byte(n.code)]
			}
		}
	case 2:
		if !t.limits.valid(n.path) {
			return zero, Invalid
		}
		i := sort.Search(len(t.paths), func(i int) bool { return t.paths[i].path >= n.path })
		if i < len(t.paths) && t.paths[i].path == n.path {
			slot = t.paths[i].slot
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
