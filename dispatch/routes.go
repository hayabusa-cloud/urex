// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package dispatch selects a guarded application action by code or literal path.
// Give each action at least one name. Additional names are aliases.
// Build one table per application owner during setup.
package dispatch

import (
	"errors"
	"slices"
	"strings"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/expr"
)

// Name is a code or a literal path. Its zero value is invalid.
type Name struct {
	path string
	code uint16
	kind uint8
}

const (
	codeKind uint8 = iota + 1
	pathKind
)

// Code names an action by all sixteen bits, including zero.
func Code(n uint16) Name { return Name{code: n, kind: codeKind} }

// Path names an action by a case-sensitive, slash-led ASCII path.
func Path(s string) Name { return Name{path: s, kind: pathKind} }

// Limits bounds the bytes and segments in a path. Use the zero value for
// codes alone. Set both fields to positive values to allow paths.
type Limits struct{ PathBytes, Depth int }

func (l Limits) valid(s string) bool {
	return l.bounded(s) && l.validSegments(s)
}

func (l Limits) bounded(s string) bool {
	return len(s) >= 2 && len(s) <= l.PathBytes && s[0] == '/'
}

// validSegments takes a bounded, slash-led path.
func (l Limits) validSegments(s string) bool {
	s = s[1:]
	for depth := 1; ; depth++ {
		part, rest, more := strings.Cut(s, "/")
		if depth > l.Depth || part == "" || part == "." || part == ".." {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
				return false
			}
		}
		if !more {
			return true
		}
		s = rest
	}
}

// Handler sees the body and current context. Retained data must be owned.
type Handler[C, B, R any] func(cove.View[C, B]) R

// Middleware wraps one action. Aliases share the resulting instance.
// A wrapper may call its handler zero or more times. Passing a different
// view to the handler does not rerun the group requirements.
type Middleware[C, B, R any] func(Handler[C, B, R]) Handler[C, B, R]

// ErrRoutes reports an invalid declaration or a nil middleware result.
var ErrRoutes = errors.New("dispatch: invalid routes")

type declaration[C, B, R any] struct {
	group   int
	handler Handler[C, B, R]
	names   []Name
}

// Keep both kinds in declaration order. A context check need not copy B
// through each node of its expression.
type guard[C, B any] struct {
	context cove.Req[C]
	view    cove.Req[cove.View[C, B]]
}

// Routes is the root or a child group of an application vocabulary.
// Use New and Group. Do not copy a Routes value. Keep nested requirement
// operands immutable for the lifetime of each table.
type Routes[C, B, R any] struct {
	tree   *vocabulary[C, B, R]
	parent *Routes[C, B, R]
	id     int // One-based. Zero until an action uses this branch.
	guards []guard[C, B]
	wraps  []Middleware[C, B, R]
}

type vocabulary[C, B, R any] struct {
	root    Routes[C, B, R]
	limits  Limits
	groups  []*Routes[C, B, R] // Only groups leading to actions, parent first.
	common  int                // ID of the deepest group shared by every action.
	actions []declaration[C, B, R]
	codes   map[int]map[uint16]*Routes[C, B, R] // bit width → high bits → owner
	paths   map[int]map[string]*Routes[C, B, R] // byte length → path → owner
	invalid bool
}

// New starts an empty declaration tree. All its actions share the same
// context C, body B and result R types.
func New[C, B, R any](limits Limits) *Routes[C, B, R] {
	v := &vocabulary[C, B, R]{limits: limits}
	v.root.tree = v
	return &v.root
}

// Group inherits guards and middleware from its ancestors.
func (r *Routes[C, B, R]) Group() *Routes[C, B, R] {
	return &Routes[C, B, R]{tree: r.tree, parent: r}
}

// Require adds a guard on the incoming context.
// An unset guard causes Build to return [ErrRoutes].
func (r *Routes[C, B, R]) Require(g expr.Req[C]) {
	if g.IsZero() {
		r.tree.invalid = true
		return
	}
	r.guards = append(r.guards, guard[C, B]{context: g.Predicate()})
}

// RequireView adds a guard on the incoming context and body. Use it when
// the permitted request depends on the caller, such as a player's move limit.
// An unset guard causes Build to return [ErrRoutes].
func (r *Routes[C, B, R]) RequireView(g expr.Req[cove.View[C, B]]) {
	if g.IsZero() {
		r.tree.invalid = true
		return
	}
	r.guards = append(r.guards, guard[C, B]{view: g.Predicate()})
}

// Use installs a wrapper. The first wrapper on the root is outermost.
func (r *Routes[C, B, R]) Use(w Middleware[C, B, R]) {
	if w == nil {
		r.tree.invalid = true
		return
	}
	r.wraps = append(r.wraps, w)
}

func (r *Routes[C, B, R]) reserve[K comparable](index *map[int]map[K]*Routes[C, B, R], width int, key K) {
	if *index == nil {
		*index = make(map[int]map[K]*Routes[C, B, R])
	}
	owners := (*index)[width]
	if owners == nil {
		owners = make(map[K]*Routes[C, B, R])
		(*index)[width] = owners
	}
	if owner := owners[key]; owner != nil && owner != r {
		r.tree.invalid = true
		return
	}
	owners[key] = r
}

// ReserveBits restricts a high-bit prefix to this subtree. Suffix bits
// must be zero. Only the root may reserve zero bits.
func (r *Routes[C, B, R]) ReserveBits(code uint16, bits uint8) {
	if bits == 0 && code == 0 && r.parent == nil {
		return
	}
	if bits == 0 || bits > 16 || code<<bits != 0 {
		r.tree.invalid = true
		return
	}
	r.reserve(&r.tree.codes, int(bits), code>>(16-bits))
}

// ReservePath restricts whole path segments to this subtree. Only the root may reserve /.
func (r *Routes[C, B, R]) ReservePath(path string) {
	if path == "/" && r.parent == nil {
		return
	}
	if !r.tree.limits.valid(path) {
		r.tree.invalid = true
		return
	}
	r.reserve(&r.tree.paths, len(path), path)
}

// Action registers h under a [Code], a [Path], or several exact names.
// All names in one call share the same guards and middleware chain.
// Separate calls declare distinct actions even when they use the same h.
// Build returns [ErrRoutes] if names is empty.
func (r *Routes[C, B, R]) Action(h Handler[C, B, R], names ...Name) {
	v := r.tree
	// The first action numbers its entire branch from one. Each later
	// branch joins a path to an earlier action. On that path the join
	// and the old common group are comparable, so the smaller ID wins.
	start := len(v.groups)
	join := r
	for join != nil && join.id == 0 {
		v.groups = append(v.groups, join)
		join = join.parent
	}
	slices.Reverse(v.groups[start:])
	for i := start; i < len(v.groups); i++ {
		v.groups[i].id = i + 1
	}
	if join == nil {
		v.common = r.id
	} else {
		v.common = min(v.common, join.id)
	}
	v.actions = append(v.actions, declaration[C, B, R]{r.id, h, slices.Clone(names)})
}

type groupRange struct{ rank, size int }

func (s groupRange) contains(rank int) bool {
	return s.rank <= rank && rank < s.rank+s.size
}

// Reservation checks share one interval index for the duration of Build.
type reservations[C, B, R any] struct {
	*vocabulary[C, B, R]
	spans []groupRange
}

func (v *reservations[C, B, R]) allowed(owner *Routes[C, B, R], group int) bool {
	if owner == nil {
		return true
	}
	id := owner.id
	if id == 0 || id > group {
		return false // Unused branch or registered after the action's group.
	}
	if id <= v.common || id == group {
		return true
	}
	// Registration order alone cannot distinguish a sibling from an ancestor.
	if v.spans == nil {
		v.spans = v.ranges()
	}
	return v.spans[id-v.common].contains(v.spans[group-v.common].rank)
}

// Contract the common path into the root at index zero. Every remaining
// group has a parent at or below the last common group.
func (v *vocabulary[C, B, R]) ranges() []groupRange {
	groups := v.groups[v.common:]
	spans := make([]groupRange, len(groups)+1)
	spans[0].size = 1
	for i, g := range slices.Backward(groups) {
		spans[i+1].size++
		spans[g.parent.id-v.common].size += spans[i+1].size
	}
	// Each child takes its size from the high end. Once all children
	// have taken their share, the parent's rank is its interval's low end.
	spans[0].rank = len(spans)
	for i, g := range groups {
		p, c := &spans[g.parent.id-v.common], &spans[i+1]
		c.rank = p.rank
		p.rank -= c.size
	}
	return spans
}

// At each prefix length only one reservation can match. A narrower
// reservation never overrides a broader one, even on the same action.
func (v *reservations[C, B, R]) permits(n Name, group int) bool {
	switch n.kind {
	case codeKind:
		for width, owners := range v.codes {
			if !v.allowed(owners[n.code>>(16-width)], group) {
				return false
			}
		}
	case pathKind:
		if !v.limits.valid(n.path) {
			return false
		}
		if len(v.paths) == 0 {
			return true
		}
		for path := n.path; path != ""; path = path[:strings.LastIndexByte(path, '/')] {
			if owners := v.paths[len(path)]; owners != nil && !v.allowed(owners[path], group) {
				return false
			}
		}
	default:
		return false
	}
	return true
}
