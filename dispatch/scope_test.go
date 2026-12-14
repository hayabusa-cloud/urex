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
		// The first three IDs collapse into a single root.
		groups[0] = root.Group().Group()
		for i, p := range parent {
			if p >= 0 {
				groups[i] = groups[p].Group()
			}
			groups[i].Action(func(cove.View[byte, byte]) int { return i }, Code(uint16(i)))
		}
		unused := root.Group()
		unused.ReserveBits(0xffff, 16)
		check := reservations[byte, byte, int]{vocabulary: root.tree}
		last := groups[len(groups)-1]
		if check.permits(Code(0xffff), last.id) || !check.allowed(root, last.id) ||
			!check.allowed(groups[0], last.id) || !check.allowed(last, last.id) ||
			check.allowed(last, groups[0].id) || check.spans != nil {
			t.Fatal(parent, "direct checks", check.spans)
		}
		// An earlier local group can be a sibling or an ancestor.
		check.allowed(groups[1], last.id)
		spans := check.spans
		if len(spans) != len(groups) {
			t.Fatal(parent, "intervals", spans)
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
				if check.allowed(owner, target.id) != (k == i) || spans[i].contains(spans[j].rank) != (k == i) {
					t.Fatal(parent, "owner", i, "target", j, spans)
				}
			}
			if s := spans[i]; s.size != want || s.rank < 1 || s.rank+s.size > len(spans)+1 {
				t.Fatal(parent, "owner", i, s, "want size", want)
			}
		}
	}
	visit(1)
}

func TestSharedBuildSnapshot(t *testing.T) {
	type view = cove.View[bool, int]
	type handler = Handler[bool, int, int]
	root := New[bool, int, int](Limits{PathBytes: 4, Depth: 2})
	shared := root.Group()
	shared.ReserveBits(0x1000, 4)
	shared.ReservePath("/a")
	shared.Require(cove.ExprAtom(func(grant bool) bool { return grant }))
	body := func(v view) int { return v.Value }
	shared.Group().Action(body, Code(0x1001), Path("/a/x"))
	shared.Group().Action(body, Code(0x1002))
	made := 0
	shared.Use(func(next handler) handler {
		made++
		if made == 1 {
			// Shorten the common path before the second constructor runs.
			root.Action(body, Code(9))
		}
		instance := made
		return func(v view) int { return instance + next(v) }
	})
	first, err := root.Build()
	if err != nil || made != 2 {
		t.Fatal(err, made)
	}
	second, err := root.Build()
	if err != nil || made != 4 {
		t.Fatal(err, made)
	}
	check := func(table *Table[bool, int, int], name Name, want int) {
		t.Helper()
		if got, st := table.Apply(name, cove.Observe(true, 10)); st != Hit || got != want {
			t.Fatal(name, got, st, "want", want)
		}
		if _, st := table.Apply(name, cove.Observe(false, 10)); st != Denied {
			t.Fatal(name, st)
		}
	}
	check(first, Code(0x1001), 11)
	check(first, Path("/a/x"), 11)
	check(first, Code(0x1002), 12)
	check(second, Code(0x1001), 13)
	check(second, Path("/a/x"), 13)
	check(second, Code(0x1002), 14)
	if _, st := first.Apply(Code(9), cove.Observe(false, 10)); st != Miss {
		t.Fatal(st)
	}
	if got, st := second.Apply(Code(9), cove.Observe(false, 10)); st != Hit || got != 10 {
		t.Fatal(got, st)
	}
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
		if len(table.common) != common || linkCount(table.branches) != links || cap(table.common) != len("abcde") {
			t.Fatal(order, outside, "shared, links, total", len(table.common), linkCount(table.branches), cap(table.common))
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

func TestGuardRows(t *testing.T) {
	type view = cove.View[byte, byte]
	type table = Table[byte, byte, int]
	root := New[byte, byte, int](Limits{PathBytes: 2, Depth: 1})
	left, right := root.Group(), root.Group()
	leaf := left.Group().Group()
	trace := make([]byte, 0, 5)
	check := func(tag byte) cove.ReqExpr[view] {
		return cove.ExprAtom(func(v view) bool {
			trace = append(trace, tag)
			return v.Value != tag
		})
	}
	// The first action gets the last slot. Its checks straddle an
	// empty group, while both checks on the second are in one group.
	left.RequireView(check('a'))
	leaf.RequireView(check('b'))
	right.RequireView(check('c'))
	right.RequireView(check('d'))
	leaf.Action(func(view) int { return 1 }, Path("/l"), Path("/a"))
	right.Action(func(view) int { return 2 }, Code(7), Path("/r"))
	build := func(shared, total, stride int) *table {
		t.Helper()
		tbl, err := root.Build()
		if err != nil || len(tbl.common) != shared || cap(tbl.common) != total || tbl.stride != stride {
			t.Fatal(shared, total, stride, tbl, err)
		}
		if stride != 0 && (tbl.local != nil || tbl.branches != nil) {
			t.Fatal("unexpected row index")
		}
		return tbl
	}
	bare := build(0, 4, 2)
	root.Require(cove.ExprAtom(func(c byte) bool {
		trace = append(trace, 's')
		return c != 's'
	}))
	shared := build(1, 5, 2)
	// Six local checks divide evenly, but the paths have lengths 2 and 4.
	right.RequireView(check('e'))
	right.RequireView(check('f'))
	uneven := build(1, 7, 0)
	leaf.RequireView(check('g'))
	leaf.RequireView(check('h'))
	full := build(1, 9, 4)
	// All four paths now have length 4, but each declaration is used twice.
	leaf.Action(func(view) int { return 3 }, Code(3))
	right.Action(func(view) int { return 4 }, Code(4))
	repeated := build(1, 9, 0)

	// Read every snapshot after the final rebuild. Stop at each possible
	// refusal and also admit the complete path.
	verify := func(tbl *table, want int, checks string, names ...Name) {
		t.Helper()
		for _, name := range names {
			for i := 0; i <= len(checks); i++ {
				stop, result, status := byte(0), want, Hit
				if i < len(checks) {
					stop, result, status = checks[i], 0, Denied
				}
				trace = trace[:0]
				got, st := tbl.Apply(name, cove.Observe(stop, stop))
				if got != result || st != status || string(trace) != checks[:min(i+1, len(checks))] {
					t.Fatal(name, checks, i, got, st, string(trace))
				}
			}
		}
	}
	for _, tc := range []struct {
		tbl         *table
		left, right string
	}{
		{bare, "ab", "cd"}, {shared, "sab", "scd"}, {uneven, "sab", "scdef"},
		{full, "sabgh", "scdef"}, {repeated, "sabgh", "scdef"},
	} {
		verify(tc.tbl, 1, tc.left, Path("/l"), Path("/a"))
		verify(tc.tbl, 2, tc.right, Code(7), Path("/r"))
	}
	verify(repeated, 3, "sabgh", Code(3))
	verify(repeated, 4, "scdef", Code(4))
	if n := testing.AllocsPerRun(50, func() {
		trace = trace[:0]
		full.Apply(Path("/a"), view{})
	}); n != 0 {
		t.Fatal("row lookup allocations", n)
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
	if err != nil || len(first.common) != 1 || cap(first.common) != 3 {
		t.Fatal(first, err)
	}
	second, err := root.Build()
	if err != nil || len(second.common) != 0 || cap(second.common) != 3 || linkCount(second.branches) != 1 {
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
			// Keep the two-path cases irregular even in the smallest tables.
			if i%2 == 0 || i == 1 {
				names[i][0] = Code(uint16(i))
			}
			groups[i%tc.paths].Group().Action(func(view) int { return i + 1 }, names[i][:]...)
		}
		table, err := root.Build()
		if err != nil || len(table.common) != 1 || linkCount(table.branches) != tc.paths-2 {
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

// Each letter identifies a separate group. Registration runs backwards
// so that the first occurrence of a path need not equal its slot key.
func TestGuardSlotField(t *testing.T) {
	type view = cove.View[byte, int]
	for _, tc := range []struct {
		paths string
		spans int
		shift uint
		mask  uint64
		words int
	}{
		{"bab", 2, 0, 0, 0},               // The low bit needs no descriptor.
		{"cadbcadbc", 4, 0, 0, 0},         // A partial second period.
		{"aaaabb", 6, 0, 0, 0},            // A descriptor would cost the saving.
		{"aaaabbb", 2, 2, 1, 0},           // A partial last block.
		{"ccccaaaabb", 3, 2, 3, 0},        // Three used values in a two-bit field.
		{"ddddaaaaccccbbbbe", 5, 2, 7, 0}, // A three-bit field needs no rounding.
		{"bbaabbaabba", 2, 1, 1, 0},       // Repeated blocks above bit zero.
		{"aabbbbbbcc", 3, 1, 3, 1},        // Two field values cannot name three paths.
		{"abacabacabac", 3, 1, 3, 1},      // Bit zero is stable but bit one splits a.
	} {
		root := New[byte, int, int](Limits{})
		var groups [5]*Routes[byte, int, int]
		for i := len(tc.paths) - 1; i >= 0; i-- {
			tag := tc.paths[i]
			g := groups[tag-'a']
			if g == nil {
				g = root.Group()
				g.Require(cove.ExprAtom(func(grant byte) bool { return grant == tag }))
				groups[tag-'a'] = g
			}
			g.Action(func(view) int { return i + 1 }, Code(uint16(i)), Code(uint16(256+i)))
		}
		tbl, err := root.Build()
		if err != nil || len(tbl.local) != tc.spans {
			t.Fatal(tc, tbl, err)
		}
		b := tbl.branches
		if tc.mask == 0 {
			if b != nil {
				t.Fatal(tc, "unexpected descriptor", b)
			}
		} else if b == nil || b.shift != tc.shift || b.mask != tc.mask || len(b.keys) != tc.words {
			t.Fatal(tc, b)
		}
		for i := range tc.paths {
			for _, name := range []Name{Code(uint16(i)), Code(uint16(256 + i))} {
				if got, st := tbl.Apply(name, view{Ctx: tc.paths[i]}); got != i+1 || st != Hit {
					t.Fatal(tc, i, name, got, st)
				}
				if got, st := tbl.Apply(name, view{Ctx: tc.paths[i] ^ 1}); got != 0 || st != Denied {
					t.Fatal(tc, i, name, got, st)
				}
			}
		}
	}
}

// Start with one private check per action. Adding a second action
// at each leaf makes even those checks shared and moves the old slots.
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
	if err != nil || first.stride != 1 || len(first.local) != 3 || first.branches != nil {
		t.Fatal(first, err)
	}
	for i, leaf := range leaves {
		leaf.Action(func(view) int { return 3 - i }, Code(uint16(3-i)))
	}
	second, err := root.Build()
	if err != nil || second.stride != 0 || len(second.local) != 3 ||
		linkCount(second.branches) != 1 || len(second.branches.keys) != 1 {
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

func TestGuardCut(t *testing.T) {
	type view = cove.View[int, int]
	trace := make([]int, 0, 6)
	check := func(tag int) cove.ReqExpr[view] {
		return cove.ExprAtom(func(v view) bool {
			trace = append(trace, tag)
			return v.Value != tag
		})
	}
	// After the common check, one path has only private checks.
	// Two others share the first branch and then split again.
	root := New[int, int, int](Limits{PathBytes: 8, Depth: 1})
	root.RequireView(check(1))
	fork := root.Group()
	fork.RequireView(check(2))
	left, right := fork.Group(), fork.Group()
	parents := []*Routes[int, int, int]{root, fork, left, right}
	words := [][]int{{1}, {1, 2}, {1, 2, 3}, {1, 2, 4}}
	const count = 131 // Cross two packed words and end on a partial period.
	var paths [count]Name
	var last *Routes[int, int, int]
	for i := count - 1; i >= 0; i-- {
		g := parents[i%4].Group()
		g.RequireView(check(10 + 2*i))
		if i%2 == 0 {
			g = g.Group().Group()
		}
		g.RequireView(check(11 + 2*i))
		paths[i] = Path("/" + strconv.Itoa(i))
		g.Group().Action(func(view) int { return i + 1 }, Code(uint16(i)), paths[i])
		last = g
	}
	// One bit distinguishes the fork from the empty local prefix.
	flat, err := root.Build()
	if err != nil || len(flat.common) != 1 || cap(flat.common) != 2+2*count ||
		flat.stride != 2 || len(flat.local) != 2 || flat.branches == nil ||
		len(flat.branches.links) != 0 || flat.branches.shift != 0 || len(flat.branches.keys) != 3 {
		t.Fatal(flat, err)
	}
	left.RequireView(check(3))
	right.RequireView(check(4))
	// The low two slot bits now select the entire prefix, including
	// the empty path. The descriptor still carries the link at the fork.
	nested, err := root.Build()
	if err != nil || len(nested.common) != 1 || cap(nested.common) != 4+2*count ||
		nested.stride != 2 || len(nested.local) != 4 || linkCount(nested.branches) != 1 ||
		nested.branches.shift != 0 || nested.branches.mask != 3 || nested.branches.keys != nil {
		t.Fatal(nested, err)
	}
	// Changing one private width restores the whole tree for this build.
	last.RequireView(check(5))
	uneven, err := root.Build()
	const roots = 1 + (count+3)/4 // The fork and the children under root.
	if err != nil || uneven.stride != 0 || len(uneven.local) != count ||
		linkCount(uneven.branches) != count-roots || cap(uneven.common) != 5+2*count {
		t.Fatal(uneven, err)
	}
	for i, path := range paths {
		for _, tbl := range []*Table[int, int, int]{flat, nested, uneven} {
			prefix := words[i%4]
			if tbl == flat && len(prefix) > 2 {
				prefix = prefix[:2]
			}
			want := append(slices.Clone(prefix), 10+2*i, 11+2*i)
			if tbl == uneven && i == 0 {
				want = append(want, 5)
			}
			for _, name := range []Name{Code(uint16(i)), path} {
				for j := 0; j <= len(want); j++ {
					stop, result, status := 0, i+1, Hit
					if j < len(want) {
						stop, result, status = want[j], 0, Denied
					}
					trace = trace[:0]
					got, st := tbl.Apply(name, cove.Observe(0, stop))
					if st != status || got != result || !slices.Equal(trace, want[:min(j+1, len(want))]) {
						t.Fatal(name, j, tbl.stride, got, st, trace, want)
					}
				}
			}
		}
	}
	if n := testing.AllocsPerRun(50, func() {
		trace = trace[:0]
		nested.Apply(paths[3], view{})
	}); n != 0 {
		t.Fatal("cut lookup allocations", n)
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
		if err != nil || len(table.common) != 1 || cap(table.common) != nodes+1 || linkCount(table.branches) != 255 {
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
