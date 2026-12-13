// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch_test

import (
	"strings"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/urex/dispatch"
)

type routes = dispatch.Routes[bool, int, int]
type handler = dispatch.Handler[bool, int, int]

func body(v cove.View[bool, int]) int { return v.Value }
func program() *routes                { return dispatch.New[bool, int, int](dispatch.Limits{PathBytes: 16, Depth: 2}) }

func TestReservationScope(t *testing.T) {
	// The action belongs to a leaf. Give one reservation at a time to a
	// sibling, leaving all narrower and broader reservations on the branch.
	const center = 0xa53d
	paths := []string{"/a", "/a/bb", "/a/bb/ccc"}
	check := func(code int, path string, foreignBits int, foreignPath string) {
		t.Helper()
		root := dispatch.New[bool, int, int](dispatch.Limits{PathBytes: 16, Depth: 3})
		parent := root.Group()
		leaf, sibling := parent.Group(), parent.Group()
		made := 0
		root.Use(func(h handler) handler { made++; return h })
		leaf.Action(body, dispatch.Code(uint16(code)), dispatch.Path(path))

		// Interpret the declarations as intervals and literal segment prefixes.
		valid := true
		for width := 1; width <= 16; width++ {
			size := 65536 >> width
			start := center / size * size
			owner := parent
			if width == foreignBits {
				owner = sibling
			}
			if start <= code && code < start+size && owner == sibling {
				valid = false
			}
			owner.ReserveBits(uint16(start), uint8(width))
		}
		for _, prefix := range paths {
			owner := leaf
			if prefix == foreignPath {
				owner = sibling
			}
			if (path == prefix || strings.HasPrefix(path, prefix+"/")) && owner == sibling {
				valid = false
			}
			owner.ReservePath(prefix)
		}
		table, err := root.Build()
		if valid && (err != nil || table == nil || made != 1) ||
			!valid && (err != dispatch.ErrRoutes || table != nil || made != 0) {
			t.Fatalf("code %04x path %q foreign %d bits %q valid %t constructors %d error %v", code, path, foreignBits, foreignPath, valid, made, err)
		}
	}
	for width := 1; width <= 16; width++ {
		size := 65536 >> width
		lo := center &^ (size - 1)
		for _, code := range []int{lo - 1, lo, center, lo + size - 1, lo + size} {
			if code >= 0 && code < 65536 {
				check(code, paths[2], width, "")
			}
		}
	}
	for _, prefix := range paths {
		for _, path := range []string{"/a", "/ab", "/a/bb", "/a/bbc", "/a/cc", "/a/bb/ccc", "/a/bb/ccd"} {
			check(center, path, 0, prefix)
		}
	}
}

func TestReservationOrder(t *testing.T) {
	for _, bits := range []bool{false, true} {
		for _, bad := range []bool{false, true} {
			for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
				root := program()
				outer := root.Group()
				inner := outer.Group()
				if bad {
					inner = root.Group()
				}
				made := 0
				root.Use(func(h handler) handler { made++; return h })
				for _, op := range order {
					switch op {
					case 0:
						if bits {
							outer.ReserveBits(0x2100, 8)
						} else {
							outer.ReservePath("/match")
						}
					case 1:
						if bits {
							inner.ReserveBits(0x2101, 16)
						} else {
							inner.ReservePath("/match/fill")
						}
					case 2:
						inner.Action(body, dispatch.Code(0x2101), dispatch.Path("/match/fill"))
					}
				}
				_, err := root.Build()
				if bad && (err == nil || made != 0) || !bad && (err != nil || made != 1) {
					t.Fatalf("bits %v bad %v order %v made %d error %v", bits, bad, order, made, err)
				}
			}
		}
	}
}

func TestBadRoutes(t *testing.T) {
	for i, invalid := range []func(*routes){
		func(r *routes) { r.Use(nil) },
		func(r *routes) { r.Action(nil, dispatch.Code(1)) },
		func(r *routes) { r.Action(body) },
		func(r *routes) { r.Action(body, dispatch.Name{}) },
		func(r *routes) { r.Action(body, dispatch.Code(0)) },
		func(r *routes) { r.Action(body, dispatch.Path("/a")) },
		func(r *routes) { r.Action(body, dispatch.Path("/.")) },
		func(r *routes) { r.Action(body, dispatch.Code(1), dispatch.Path("/a/..%")) },
		func(r *routes) { r.Action(body, dispatch.Path("/b"), dispatch.Path("/b/c/d")) },
		func(r *routes) { r.Action(body, dispatch.Code(1), dispatch.Path("/1234567890123456")) },
		func(r *routes) { r.Group().ReservePath("/") },
		func(r *routes) { r.Group().ReserveBits(0, 0) },
		func(r *routes) { r.ReserveBits(1, 0) },
		func(r *routes) { r.Group().ReserveBits(0x8000, 1); r.Group().ReserveBits(0x8000, 1) },
		func(r *routes) { r.Group().ReserveBits(0, 1) },
		func(r *routes) {
			deep := r.Group().Group()
			deep.ReservePath("/x")
			deep.Action(body, dispatch.Path("/x/y"))
			r.Group().Action(body, dispatch.Path("/x"))
		},
		func(r *routes) { r.ReservePath("/a//b") },
		func(r *routes) { r.ReserveBits(0x2101, 8) },
		func(r *routes) { r.ReserveBits(0, 17) },
		func(r *routes) { r.Group().ReservePath("/p"); r.Group().ReservePath("/p") },
		func(r *routes) { r.Use(func(handler) handler { return nil }) },
	} {
		r := program()
		r.Action(body, dispatch.Code(0), dispatch.Path("/a"))
		invalid(r)
		if table, err := r.Build(); err == nil || table != nil {
			t.Fatalf("invalid declaration %d", i)
		}
	}
	if _, err := program().Group().Build(); err == nil {
		t.Fatal("built subgroup")
	}
}

func TestActionScope(t *testing.T) {
	r := program()
	g := r.Group()
	made, left, checks := 0, 1, 0
	r.Require(cove.ExprAtom(func(ok bool) bool { return ok }))
	g.Require(cove.ExprAtom(func(bool) bool { checks++; return true }))
	r.Use(func(h handler) handler {
		made++
		return func(v cove.View[bool, int]) int {
			if left == 0 {
				return -1
			}
			left--
			return 1 + h(v)
		}
	})
	g.Use(func(h handler) handler { return func(v cove.View[bool, int]) int { return 2 * h(v) } })
	names := []dispatch.Name{dispatch.Code(0), dispatch.Path("/a"), dispatch.Code(0), dispatch.Path("/a")}
	g.Action(body, names...)
	names[0] = dispatch.Code(9)
	tbl, err := r.Build()
	if err != nil || made != 1 {
		t.Fatal(err, made)
	}
	g.Require(cove.ExprFalse[bool]())
	r.Action(body, dispatch.Path("/b"))
	if _, s := tbl.Apply(names[1], cove.Observe(false, 2)); s != dispatch.Denied || checks != 0 {
		t.Fatal(s, checks)
	}
	if n, s := tbl.Apply(dispatch.Code(0), cove.Observe(true, 2)); n != 5 || s != dispatch.Hit {
		t.Fatal(n, s)
	}
	if n, s := tbl.Apply(names[1], cove.Observe(true, 2)); n != -1 || s != dispatch.Hit || checks != 2 {
		t.Fatal(n, s, checks)
	}
	if _, s := tbl.Apply(dispatch.Path("/b"), cove.Observe(true, 2)); s != dispatch.Miss {
		t.Fatal(s)
	}
	// The same path repeated above is harmless within one action.
	// Giving it to a second action must fail before any new wrapper runs.
	r.Action(body, dispatch.Path("/z"), dispatch.Path("/a"))
	if next, err := r.Build(); next != nil || err != dispatch.ErrRoutes || made != 1 {
		t.Fatal(next, err, made)
	}
}

func TestGroupSnapshot(t *testing.T) {
	r := program()
	left, right := r.Group(), r.Group()
	permit := true
	r.Require(cove.ExprAtom(func(ok bool) bool { return ok }))
	left.Require(cove.ExprAtom(func(bool) bool { return permit }))
	made, late := 0, 0
	r.Use(func(next handler) handler {
		made++
		if made == 1 {
			// Constructors run after every group's declaration has frozen.
			right.Require(cove.ExprFalse[bool]())
			left.Use(func(h handler) handler { late++; return h })
		}
		id := made
		return func(v cove.View[bool, int]) int {
			result := id * next(v)
			id = 0
			return result
		}
	})
	one, alias := dispatch.Code(1), dispatch.Path("/one")
	two, three := dispatch.Path("/two"), dispatch.Code(3)
	left.Action(body, one, alias)
	right.Action(body, two)
	left.Action(body, three)

	first, err := r.Build()
	if err != nil || made != 3 || late != 0 {
		t.Fatal(err, made, late)
	}
	second, err := r.Build()
	if err != nil || made != 6 || late != 2 {
		t.Fatal(err, made, late)
	}
	check := func(table *dispatch.Table[bool, int, int], name dispatch.Name, want int, status dispatch.Status) {
		t.Helper()
		if got, st := table.Apply(name, cove.Observe(true, 1)); got != want || st != status {
			t.Fatal(name, got, st, "want", want, status)
		}
	}
	check(first, one, 1, dispatch.Hit)
	permit = false
	check(first, alias, 0, dispatch.Denied)
	check(first, three, 0, dispatch.Denied)
	check(first, two, 2, dispatch.Hit)
	permit = true
	check(first, alias, 0, dispatch.Hit)
	check(first, three, 3, dispatch.Hit)
	check(second, alias, 4, dispatch.Hit)
	check(second, two, 0, dispatch.Denied)
}

func TestAliasHistories(t *testing.T) {
	code, path := dispatch.Code(1), dispatch.Path("/one")
	for _, names := range [][]dispatch.Name{{code}, {path}, {code, path}} {
		r := program()
		checks := 0
		r.Require(cove.ExprAtom(func(grant bool) bool { checks++; return grant }))
		r.Use(func(next handler) handler {
			allowed := true
			return func(v cove.View[bool, int]) int {
				if !allowed {
					return 0
				}
				allowed = false
				return next(v) + next(v)
			}
		})
		calls := 0
		r.Action(func(v cove.View[bool, int]) int { calls++; return v.Value }, names...)
		for _, first := range names {
			for _, second := range names {
				table, err := r.Build()
				if err != nil {
					t.Fatal(err)
				}
				checks, calls = 0, 0
				// Denial leaves the allowance intact. Changing the name cannot renew it.
				_, denied := table.Apply(first, cove.Observe(false, 7))
				a, sa := table.Apply(first, cove.Observe(true, 7))
				b, sb := table.Apply(second, cove.Observe(true, 7))
				if denied != dispatch.Denied || sa != dispatch.Hit || sb != dispatch.Hit || a != 14 || b != 0 || checks != 3 || calls != 2 {
					t.Fatal(names, first, second, denied, a, b, checks, calls)
				}
			}
		}
	}
}
