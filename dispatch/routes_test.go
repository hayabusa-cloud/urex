// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch_test

import (
	"strings"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/urex/dispatch"
)

type routes = dispatch.Routes[bool, int, int]
type handler = dispatch.Handler[bool, int, int]

func body(v cove.View[bool, int]) int { return v.Value }
func program() *routes                { return dispatch.New[bool, int, int](dispatch.Limits{PathBytes: 16, Depth: 2}) }

func TestUnsetGuardInvalidatesTree(t *testing.T) {
	for _, declare := range []func(*routes){
		func(r *routes) { r.Require(expr.Req[bool]{}) },
		func(r *routes) { r.RequireView(expr.Req[cove.View[bool, int]]{}) },
	} {
		root := program()
		child := root.Group()
		declare(child)
		child.Action(body, dispatch.Code(1))
		if table, err := root.Build(); table != nil || err != dispatch.ErrRoutes {
			t.Fatalf("unset guard built table %v with error %v", table, err)
		}
	}
}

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

func TestReservationGrowth(t *testing.T) {
	root := program()
	left, right := root.Group(), root.Group()
	left.ReserveBits(0x1000, 4)
	right.ReservePath("/right")
	empty, err := root.Build()
	if err != nil || empty == nil {
		t.Fatal(empty, err)
	}
	right.Action(body, dispatch.Path("/right"))
	code := dispatch.Code(0x1001)
	made := 0
	root.Use(func(next handler) handler {
		made++
		if made == 1 {
			// Activate a previously unused owner during construction.
			left.Group().Action(body, code, dispatch.Path("/left/a"))
		}
		return next
	})
	first, err := root.Build()
	if err != nil || made != 1 {
		t.Fatal(err, made)
	}
	if _, st := empty.Apply(dispatch.Path("/right"), cove.Observe(true, 7)); st != dispatch.Miss {
		t.Fatal(st)
	}
	// The right subtree now spans nonconsecutive registration IDs.
	right.Group().Action(body, dispatch.Code(2), dispatch.Path("/right/b"))
	second, err := root.Build()
	if err != nil || made != 4 {
		t.Fatal(err, made)
	}
	for _, name := range []dispatch.Name{code, dispatch.Path("/left/a"), dispatch.Path("/right/b")} {
		if _, st := first.Apply(name, cove.Observe(true, 7)); st != dispatch.Miss {
			t.Fatal(name, st)
		}
		if got, st := second.Apply(name, cove.Observe(true, 7)); st != dispatch.Hit || got != 7 {
			t.Fatal(name, got, st)
		}
	}
	left.Action(body, dispatch.Code(0x1002), dispatch.Path("/right/c"))
	if bad, err := root.Build(); err != dispatch.ErrRoutes || bad != nil || made != 4 {
		t.Fatal(bad, err, made)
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
	r.Require(expr.Atom(func(ok bool) bool { return ok }))
	g.Require(expr.Atom(func(bool) bool { checks++; return true }))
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
	g.Require(expr.False[bool]())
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
	r.Require(expr.Atom(func(ok bool) bool { return ok }))
	left.Require(expr.Atom(func(bool) bool { return permit }))
	made, late := 0, 0
	r.Use(func(next handler) handler {
		made++
		if made == 1 {
			// Constructors run after every group's declaration has frozen.
			right.Require(expr.False[bool]())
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

func TestConstructorSnapshot(t *testing.T) {
	root := program()
	middle := root.Group()
	inner := middle.Group().Group()
	var trace string
	record := func(tag string) dispatch.Middleware[bool, int, int] {
		return func(next handler) handler {
			trace += tag
			return next
		}
	}
	root.Use(record("a"))
	root.Use(record("b"))
	middle.Use(record("c"))
	refuse := false
	middle.Use(func(next handler) handler {
		trace += "d"
		if refuse {
			return nil
		}
		return next
	})
	inner.Use(func(next handler) handler {
		trace += "e"
		// Extend both an active list and one that has yet to run.
		inner.Use(record("f"))
		root.Use(record("g"))
		return next
	})
	inner.Action(body, dispatch.Code(0), dispatch.Path("/alias"))
	middle.Action(body, dispatch.Code(1))

	// The second build sees exactly the additions from the first.
	for _, want := range []string{"edcba" + "dcba", "fedcgba" + "dcgba"} {
		trace = ""
		if table, err := root.Build(); err != nil || table == nil || trace != want {
			t.Fatal(err, trace, "want", want)
		}
	}
	// No further local or outer constructor or later action may run.
	trace, refuse = "", true
	if table, err := root.Build(); err != dispatch.ErrRoutes || table != nil || trace != "ffed" {
		t.Fatal(table, err, trace)
	}
}

func TestGuardOrder(t *testing.T) {
	type view = cove.View[int, int]
	r := dispatch.New[int, int, int](dispatch.Limits{PathBytes: 8, Depth: 1})
	g := r.Group()
	var trace string
	// Declare the child first. Within the root a view check precedes a context check.
	g.RequireView(expr.Atom(func(v view) bool { trace += " limit"; return v.Value <= v.Ctx }))
	r.RequireView(expr.Atom(func(v view) bool { trace += "step"; return v.Value > 0 }))
	r.Require(expr.Atom(func(limit int) bool { trace += " grant"; return limit > 0 }))
	r.Use(func(next dispatch.Handler[int, int, int]) dispatch.Handler[int, int, int] {
		return func(v view) int {
			trace += " wrap"
			v.Value++ // Delegation does not recheck the new distance.
			return next(v) + next(v)
		}
	})
	code, path := dispatch.Code(1), dispatch.Path("/move")
	g.Action(func(v view) int { trace += " run"; return v.Value }, code, path)
	table, err := r.Build()
	if err != nil || trace != "" {
		t.Fatal(err, trace)
	}
	g.RequireView(expr.False[view]()) // Only future tables see this guard.
	check := func(name dispatch.Name, limit, step, want int, status dispatch.Status, calls string) {
		t.Helper()
		trace = ""
		got, st := table.Apply(name, cove.Observe(limit, step))
		if got != want || st != status || trace != calls {
			t.Fatalf("%v limit %d step %d: got %d %v %q, want %d %v %q", name, limit, step, got, st, trace, want, status, calls)
		}
	}
	check(dispatch.Path("/.."), 3, 3, 0, dispatch.Invalid, "")
	check(dispatch.Code(2), 3, 3, 0, dispatch.Miss, "")
	for _, name := range []dispatch.Name{code, path} {
		check(name, 3, 0, 0, dispatch.Denied, "step")
		check(name, 0, 3, 0, dispatch.Denied, "step grant")
		check(name, 2, 3, 0, dispatch.Denied, "step grant limit")
		check(name, 3, 3, 8, dispatch.Hit, "step grant limit wrap run run")
	}
}

func TestAliasHistories(t *testing.T) {
	code, path := dispatch.Code(1), dispatch.Path("/one")
	for _, names := range [][]dispatch.Name{{code}, {path}, {code, path}} {
		r := program()
		checks := 0
		r.Require(expr.Atom(func(grant bool) bool { checks++; return grant }))
		r.RequireView(expr.Atom(func(v cove.View[bool, int]) bool { return v.Value > 0 }))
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
				_, invalidStep := table.Apply(first, cove.Observe(true, -1))
				if denied != dispatch.Denied || invalidStep != dispatch.Denied || checks != 2 || calls != 0 {
					t.Fatal(names, first, denied, invalidStep, checks, calls)
				}
				a, sa := table.Apply(first, cove.Observe(true, 7))
				b, sb := table.Apply(second, cove.Observe(true, 7))
				if sa != dispatch.Hit || sb != dispatch.Hit || a != 14 || b != 0 || checks != 4 || calls != 2 {
					t.Fatal(names, first, second, a, b, checks, calls)
				}
				if n := testing.AllocsPerRun(50, func() {
					table.Apply(first, cove.Observe(true, -1))
					table.Apply(second, cove.Observe(true, 7))
				}); n != 0 {
					t.Fatal(names, first, second, n)
				}
			}
		}
	}
}
