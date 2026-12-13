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
	"strings"

	"code.hybscloud.com/cove"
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
	group   *Routes[C, B, R]
	handler Handler[C, B, R]
	names   []Name
}

// Routes is the root or a child group of an application vocabulary.
// Use New and Group. Do not copy a Routes value.
type Routes[C, B, R any] struct {
	root, parent *Routes[C, B, R]
	level        int
	guards       []cove.ReqExpr[C]
	wraps        []Middleware[C, B, R]
	limits       Limits
	actions      []declaration[C, B, R]
	codes        map[int]map[uint16]*Routes[C, B, R] // bit width → high bits → owner
	paths        map[int]map[string]*Routes[C, B, R] // byte length → path → owner
	invalid      bool
}

// New starts an empty declaration tree. All its actions share the same
// context C, body B and result R types.
func New[C, B, R any](limits Limits) *Routes[C, B, R] {
	r := &Routes[C, B, R]{limits: limits}
	r.root = r
	return r
}

// Group inherits guards and middleware from its ancestors.
func (r *Routes[C, B, R]) Group() *Routes[C, B, R] {
	return &Routes[C, B, R]{root: r.root, parent: r, level: r.level + 1}
}

// Require adds a guard. Keep nested expression operands immutable for the table lifetime.
func (r *Routes[C, B, R]) Require(g cove.ReqExpr[C]) { r.guards = append(r.guards, g) }

// Use installs a wrapper. The first wrapper on the root is outermost.
func (r *Routes[C, B, R]) Use(w Middleware[C, B, R]) {
	if w == nil {
		r.root.invalid = true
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
		r.root.invalid = true
		return
	}
	owners[key] = r
}

// ReserveBits restricts a high-bit prefix to this subtree. Suffix bits
// must be zero. Only the root may reserve zero bits.
func (r *Routes[C, B, R]) ReserveBits(code uint16, bits uint8) {
	if bits == 0 && code == 0 && r == r.root {
		return
	}
	if bits == 0 || bits > 16 || code<<bits != 0 {
		r.root.invalid = true
		return
	}
	r.reserve(&r.root.codes, int(bits), code>>(16-bits))
}

// ReservePath restricts whole path segments to this subtree. Only the root may reserve /.
func (r *Routes[C, B, R]) ReservePath(path string) {
	if path == "/" && r == r.root {
		return
	}
	if !r.root.limits.valid(path) {
		r.root.invalid = true
		return
	}
	r.reserve(&r.root.paths, len(path), path)
}

// Action registers h under a [Code], a [Path], or several exact names.
// Names in one call share a guard and middleware instances. Separate
// calls declare distinct actions even when they use the same h.
// Build returns [ErrRoutes] if names is empty.
func (r *Routes[C, B, R]) Action(h Handler[C, B, R], names ...Name) {
	r.root.actions = append(r.root.actions, declaration[C, B, R]{r, h, append([]Name(nil), names...)})
}

// At each prefix length only one reservation can match. A narrower
// reservation never overrides a broader one, even on the same action.
func (r *Routes[C, B, R]) permits(n Name, branch []*Routes[C, B, R]) bool {
	allowed := func(owner *Routes[C, B, R]) bool {
		return owner == nil || owner.level < len(branch) && branch[owner.level] == owner
	}
	switch n.kind {
	case codeKind:
		for width, owners := range r.codes {
			if !allowed(owners[n.code>>(16-width)]) {
				return false
			}
		}
	case pathKind:
		if !r.limits.valid(n.path) {
			return false
		}
		if len(r.paths) == 0 {
			return true
		}
		for path := n.path; path != ""; path = path[:strings.LastIndexByte(path, '/')] {
			if owners := r.paths[len(path)]; owners != nil && !allowed(owners[path]) {
				return false
			}
		}
	default:
		return false
	}
	return true
}
