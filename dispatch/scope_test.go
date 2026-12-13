// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch

import (
	"slices"
	"strconv"
	"testing"

	"code.hybscloud.com/cove"
)

func TestGroupRanges(t *testing.T) {
	// Enumerate all 6! parent choices for seven groups in parent-first
	// order. In particular, siblings may precede either one's descendants.
	var parent [7]int
	parent[0] = -1
	var visit func(int)
	visit = func(i int) {
		if i < len(parent) {
			for p := range i {
				parent[i] = p
				visit(i + 1)
			}
			return
		}
		var groups [len(parent)]*Routes[byte, byte, int]
		root := New[byte, byte, int](Limits{})
		groups[0] = root
		for i, p := range parent {
			if p >= 0 {
				groups[i] = groups[p].Group()
			}
			groups[i].Action(func(cove.View[byte, byte]) int { return i }, Code(uint16(i)))
		}
		if root.tree.ranges() != nil {
			t.Fatal("computed intervals without reservations")
		}
		unused := root.Group()
		unused.ReserveBits(0xffff, 16)
		spans := root.tree.ranges()
		if len(spans) != len(groups)+1 || spans[unused.id] != (groupRange{}) {
			t.Fatal(parent, spans)
		}
		for i, owner := range groups {
			want := 0
			for j, target := range groups {
				// Compare the interval against the original parent indices.
				k := j
				for k > i {
					k = parent[k]
				}
				if k == i {
					want++
				}
				if spans[owner.id].contains(spans[target.id].rank) != (k == i) {
					t.Fatal(parent, "owner", i, "target", j, spans)
				}
			}
			if s := spans[owner.id]; s.size != want || s.rank < 1 || s.rank+s.size > len(spans) {
				t.Fatal(parent, "owner", i, s, "want size", want)
			}
		}
	}
	visit(1)
}

func TestInheritedScopes(t *testing.T) {
	// Each child extends a different projection. The last group only
	// reserves names. Visit every declaration order, including leaves first.
	order := []int{0, 1, 2, 3, 4, 5}
	var visit func(int)
	visit = func(i int) {
		if i == len(order) {
			checkScopes(t, order)
			return
		}
		for j := i; j < len(order); j++ {
			order[i], order[j] = order[j], order[i]
			visit(i + 1)
			order[i], order[j] = order[j], order[i]
		}
	}
	visit(0)
}

func checkScopes(t *testing.T, order []int) {
	type view = cove.View[byte, byte]
	type handler = Handler[byte, byte, int]
	type group = Routes[byte, byte, int]
	var trace string
	wrap := func(tag string) Middleware[byte, byte, int] {
		return func(next handler) handler {
			trace += tag
			return func(v view) int {
				trace += tag
				return next(v)
			}
		}
	}
	base := New[byte, byte, int](Limits{PathBytes: 2, Depth: 1})
	root := base.Group()
	left, right := root.Group(), root.Group()
	l, r := left.Group(), right.Group()
	leaf := l.Group()
	leaf.ReservePath("/5")
	leaf.ReserveBits(5, 16)
	root.Require(cove.ExprAtom(func(c byte) bool { trace += "a"; return c != 'a' }))
	root.RequireView(cove.ExprAtom(func(v view) bool { trace += "b"; return v.Value != 'b' }))
	root.Use(wrap("R"))
	left.Use(wrap("L"))
	l.RequireView(cove.ExprAtom(func(v view) bool { trace += "c"; return v.Value != 'c' }))
	right.Require(cove.ExprAtom(func(c byte) bool { trace += "d"; return c != 'd' }))
	right.RequireView(cove.ExprAtom(func(v view) bool { trace += "e"; return v.Value != 'e' }))
	r.Use(wrap("S"))
	cases := []struct {
		group         *group
		checks, wraps string
	}{
		{root, "ab", "R"},
		{left, "ab", "RL"},
		{right, "abde", "R"},
		{l, "abc", "RL"},
		{r, "abde", "RS"},
		{leaf, "abc", "RL"},
	}
	path := func(i int) Name { return Path("/" + string(rune('0'+i))) }
	var made string
	visits := make(map[*group]int)
	for n, i := range order {
		cases[i].group.Action(func(view) int { return i + 1 }, Code(uint16(i)), path(i))
		// Walk the full path. The first group visited by all n+1 actions
		// must be the one found by registration's shorter walk.
		var common *group
		for g := cases[i].group; g != nil; g = g.parent {
			visits[g]++
			if common == nil && visits[g] == n+1 {
				common = g
			}
		}
		if root.tree.common != common.id {
			t.Fatal(order[:n+1], "common group", root.tree.common, "want", common.id)
		}
		for _, tag := range slices.Backward([]byte(cases[i].wraps)) {
			made += string(tag)
		}
	}
	// ab starts as the common path. Adding an outside action puts ab
	// inside a fork. Both layouts must run exactly the same checks.
	for _, outside := range []bool{false, true} {
		common, links := len("ab"), 0
		if outside {
			base.Action(func(view) int { return 0 }, Code(6))
			common, links = 0, 1
		}
		trace = ""
		table, err := base.Build()
		if err != nil || trace != made {
			t.Fatal(order, err, "constructors", trace, "want", made)
		}
		if table.common != common || linkCount(table.branches) != links || len(table.guards) != len("abcde") {
			t.Fatal(order, outside, "shared, links, total", table.common, linkCount(table.branches), len(table.guards))
		}
		for i, c := range cases {
			gs := c.checks
			for _, name := range []Name{Code(uint16(i)), path(i)} {
				for j := 0; j <= len(gs); j++ {
					var input view
					want, result, status := gs+c.wraps, i+1, Hit
					if j < len(gs) {
						if gs[j] == 'a' || gs[j] == 'd' {
							input.Ctx = gs[j]
						} else {
							input.Value = gs[j]
						}
						want, result, status = gs[:j+1], 0, Denied
					}
					trace = ""
					got, st := table.Apply(name, input)
					if got != result || st != status || trace != want {
						t.Fatal(order, name, got, st, trace, "want", result, status, want)
					}
				}
			}
		}
	}
}

func TestGuardSplitSnapshot(t *testing.T) {
	type view = cove.View[bool, int]
	type handler = Handler[bool, int, int]
	root := New[bool, int, int](Limits{PathBytes: 2, Depth: 1})
	branch := root.Group()
	body := func(v view) int { return v.Value }
	branch.Action(body, Code(1), Path("/b"))
	for i := range 2 {
		child := branch.Group()
		child.RequireView(cove.ExprAtom(func(v view) bool { return v.Value == i }))
		child.Action(body, Code(uint16(2+i)))
	}
	// The first build shares this late declaration. The constructor makes
	// it local to the branch in the next build. Both children still share it.
	branch.Require(cove.ExprAtom(func(grant bool) bool { return grant }))
	added := false
	branch.Use(func(h handler) handler {
		if !added {
			root.Action(body, Code(0))
			added = true
		}
		return h
	})
	first, err := root.Build()
	if err != nil || first.common != 1 || len(first.guards) != 3 {
		t.Fatal(first, err)
	}
	second, err := root.Build()
	if err != nil || second.common != 0 || len(second.guards) != 3 || linkCount(second.branches) != 1 {
		t.Fatal(second, err)
	}
	for _, table := range []*Table[bool, int, int]{first, second} {
		for _, name := range []Name{Code(1), Path("/b"), Code(2), Code(3)} {
			if got, st := table.Apply(name, cove.Observe(false, 1)); st != Denied || got != 0 {
				t.Fatal(name, got, st)
			}
		}
		if got, st := table.Apply(Code(3), cove.Observe(true, 1)); st != Hit || got != 1 {
			t.Fatal(got, st)
		}
		if _, st := table.Apply(Code(2), cove.Observe(true, 1)); st != Denied {
			t.Fatal(st)
		}
	}
	if _, st := first.Apply(Code(0), cove.Observe(false, 1)); st != Miss {
		t.Fatal(st)
	}
	if got, st := second.Apply(Code(0), cove.Observe(false, 1)); st != Hit || got != 1 {
		t.Fatal(got, st)
	}
}

func linkCount(b *guardBranches) int {
	if b == nil {
		return 0
	}
	return len(b.links)
}

// The fork has no action of its own. The root has no local checks.
// Register in reverse order, then resolve by both numeric and literal slots.
func TestGuardKeys(t *testing.T) {
	type view = cove.View[bool, int]
	for _, tc := range []struct{ actions, paths, bits int }{
		{6, 2, 0}, {7, 2, 1}, // A new descriptor plus one word costs nine words.
		{131, 2, 1}, {131, 3, 2}, {131, 4, 2}, {131, 5, 4},
		{131, 16, 4}, {131, 17, 8}, {521, 256, 8}, {521, 257, 16},
		{64, 59, 8}, {64, 60, 0}, // Four saved spans exactly pay for eight words.
		{65, 64, 0}, {65, 65, 0}, // Repeating one endpoint cannot pay for the keys.
	} {
		root := New[bool, int, int](Limits{PathBytes: 8, Depth: 1})
		root.Require(cove.ExprAtom(func(grant bool) bool { return grant }))
		fork := root.Group()
		seen := 0
		fork.Require(cove.ExprAtom(func(bool) bool {
			if seen != 0 {
				t.Fatal(tc, "repeated fork", seen)
			}
			seen = -1
			return true
		}))
		groups := make([]*Routes[bool, int, int], tc.paths)
		groups[0] = root
		for j := 1; j < tc.paths; j++ {
			groups[j] = fork.Group()
			groups[j].RequireView(cove.ExprAtom(func(v view) bool {
				if seen != -1 {
					t.Fatal(tc, "missing fork", j, seen)
				}
				seen = j
				return v.Value == j
			}))
		}
		names := make([][2]Name, tc.actions)
		for i := tc.actions - 1; i >= 0; i-- {
			id := strconv.Itoa(i)
			names[i] = [2]Name{Path("/a" + id), Path("/b" + id)}
			if i%2 == 0 {
				names[i][0] = Code(uint16(i))
			}
			groups[i%tc.paths].Group().Action(func(view) int { return i + 1 }, names[i][:]...)
		}
		table, err := root.Build()
		if err != nil || table.common != 1 || linkCount(table.branches) != tc.paths-2 {
			t.Fatal(tc, table, err)
		}
		b := table.branches
		if tc.bits == 0 {
			if len(table.local) != tc.actions || b != nil && b.keys != nil {
				t.Fatal(tc, "expected direct spans")
			}
		} else if len(table.local) != tc.paths || b == nil || 1<<b.shift != tc.bits ||
			len(b.keys) != (tc.actions*tc.bits+63)/64 {
			t.Fatal(tc, "packed spans", len(table.local), b)
		}
		for i, pair := range names {
			j := i % tc.paths
			for _, name := range pair {
				for _, v := range []view{cove.Observe(false, j), cove.Observe(true, -1), cove.Observe(true, j)} {
					seen = 0
					got, st := table.Apply(name, v)
					want, status, checks := i+1, Hit, j
					if !v.Ctx || j != 0 && v.Value != j {
						want, status = 0, Denied
					}
					if !v.Ctx {
						checks = 0
					}
					if got != want || st != status || seen != checks {
						t.Fatal(tc, i, name, v, got, st, seen, "want", want, status, checks)
					}
				}
			}
		}
		if n := testing.AllocsPerRun(50, func() {
			seen = 0
			table.Apply(names[1][0], cove.Observe(true, 1))
		}); n != 0 {
			t.Fatal(tc, "allocations", n)
		}
	}
}

// Start with one action per leaf. Inserting a lower code on each leaf
// moves the old slots and makes the same three paths worth indexing.
func TestGuardKeyRebuild(t *testing.T) {
	type view = cove.View[int, int]
	root := New[int, int, int](Limits{})
	fork := root.Group()
	fork.Require(cove.ExprAtom(func(grant int) bool { return grant > 0 }))
	leaves := []*Routes[int, int, int]{fork.Group(), fork.Group(), root.Group()}
	for i, leaf := range leaves {
		leaf.RequireView(cove.ExprAtom(func(v view) bool { return v.Value == i }))
		leaf.Action(func(view) int { return 10 + i }, Code(uint16(10+i)))
	}
	first, err := root.Build()
	if err != nil || len(first.local) != 3 || linkCount(first.branches) != 1 || first.branches.keys != nil {
		t.Fatal(first, err)
	}
	for i, leaf := range leaves {
		leaf.Action(func(view) int { return 3 - i }, Code(uint16(3-i)))
	}
	second, err := root.Build()
	if err != nil || len(second.local) != 3 || linkCount(second.branches) != 1 || len(second.branches.keys) != 1 {
		t.Fatal(second, err)
	}
	for i := range leaves {
		lower := Code(uint16(3 - i))
		if _, st := first.Apply(lower, cove.Observe(1, i)); st != Miss {
			t.Fatal(i, st)
		}
		if got, st := second.Apply(lower, cove.Observe(1, i)); got != 3-i || st != Hit {
			t.Fatal(i, got, st)
		}
		for _, table := range []*Table[int, int, int]{first, second} {
			name := Code(uint16(10 + i))
			if got, st := table.Apply(name, cove.Observe(1, i)); got != 10+i || st != Hit {
				t.Fatal(i, got, st)
			}
			if _, st := table.Apply(name, cove.Observe(1, (i+1)%3)); st != Denied {
				t.Fatal(i, st)
			}
		}
	}
}

// Each tree has 256 guarded leaves. The balanced tree needs eight
// links on its longest path. The skewed tree needs only one, even
// though the planner visits the short child first at every fork.
func TestGuardRanks(t *testing.T) {
	const nodes = 511
	type view = cove.View[int, int]
	for _, balanced := range []bool{false, true} {
		parent := func(i int) int {
			if balanced || i < 4 {
				return i / 2
			}
			return (i/2 - 1) * 2
		}
		root := New[int, int, int](Limits{})
		body := func(v view) int { return v.Value }
		root.RequireView(cove.ExprAtom(func(v view) bool { return v.Value > 0 }))
		root.Action(body, Code(0))
		groups := [nodes + 1]*Routes[int, int, int]{root}
		trace := make([]int, 0, nodes)
		for i := 1; i <= nodes; i++ {
			g := groups[parent(i)].Group()
			g.Require(cove.ExprAtom(func(stop int) bool {
				trace = append(trace, i)
				return i != stop
			}))
			g.Action(body, Code(uint16(i)))
			groups[i] = g
		}
		table, err := root.Build()
		if err != nil || table.common != 1 || len(table.guards) != nodes+1 || linkCount(table.branches) != 255 {
			t.Fatal(balanced, table, err)
		}
		longest := 0
		for _, span := range table.local {
			depth := 0
			for span.start < 0 {
				depth++
				if depth > 8 {
					t.Fatal("unbounded links", balanced, span)
				}
				span = table.branches.links[^span.start].parent
			}
			longest = max(longest, depth)
		}
		if balanced && longest != 8 || !balanced && longest != 1 {
			t.Fatal("wrong link depth", balanced, longest)
		}
		for i := 1; i <= nodes; i++ {
			trace = trace[:0]
			got, st := table.Apply(Code(uint16(i)), cove.Observe(0, i))
			if st != Hit || got != i {
				t.Fatal(balanced, i, st, got)
			}
			path := i
			for _, id := range slices.Backward(trace) {
				if id != path {
					t.Fatal(balanced, i, path, trace)
				}
				path = parent(path)
			}
			if path != 0 {
				t.Fatal(balanced, i, "missing prefix", path)
			}
		}
		// The leftmost leaf takes every link in the balanced tree.
		// In the skewed tree take a short child near the bottom.
		leaf := Code(nodes - 2)
		if balanced {
			leaf = Code((nodes + 1) / 2)
		}
		trace = trace[:0]
		if _, st := table.Apply(leaf, cove.Observe(0, 0)); st != Denied || len(trace) != 0 {
			t.Fatal(balanced, "shared refusal", st, trace)
		}
		table.Apply(leaf, cove.Observe(0, 1))
		path := slices.Clone(trace)
		for i, stop := range path {
			trace = trace[:0]
			got, st := table.Apply(leaf, cove.Observe(stop, 1))
			if st != Denied || got != 0 || !slices.Equal(trace, path[:i+1]) {
				t.Fatal(balanced, "refusal", stop, got, st, trace)
			}
		}
		if n := testing.AllocsPerRun(50, func() {
			trace = trace[:0]
			table.Apply(leaf, cove.Observe(0, 1))
		}); n != 0 {
			t.Fatal(balanced, "allocations", n)
		}
	}
}
