// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch

import (
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"testing"

	"code.hybscloud.com/cove"
)

// Both implementations use the same grammar, guard and handlers. Only the
// lookup differs.
type lookupSet struct {
	table     *Table[bool, int, int]
	limits    Limits
	guard     cove.ReqExpr[bool]
	codes     map[uint16]Handler[bool, int, int]
	paths     map[string]Handler[bool, int, int]
	hit, miss []Name
}

func (s *lookupSet) byMap(n Name, v cove.View[bool, int]) (int, Status) {
	var h Handler[bool, int, int]
	switch n.kind {
	case codeKind:
		h = s.codes[n.code]
	case pathKind:
		if !s.limits.bounded(n.path) {
			return 0, Invalid
		}
		h = s.paths[n.path]
		if h == nil && !s.limits.validSegments(n.path) {
			return 0, Invalid
		}
	default:
		return 0, Invalid
	}
	if h == nil {
		return 0, Miss
	}
	if !cove.NeedExpr(v.Ctx, s.guard) {
		return 0, Denied
	}
	return h(v), Hit
}

func newLookupSet(t testing.TB, kind string, size int) *lookupSet {
	t.Helper()
	s := &lookupSet{
		guard: cove.ExprAtom(func(grant bool) bool { return grant }),
		hit:   make([]Name, size),
		miss:  make([]Name, size),
	}
	if kind == "code" {
		s.codes = make(map[uint16]Handler[bool, int, int], size)
	} else {
		s.limits = Limits{PathBytes: 11, Depth: 2}
		s.paths = make(map[string]Handler[bool, int, int], size)
		if kind == "swapped" {
			s.codes = make(map[uint16]Handler[bool, int, int], size/2)
		}
	}
	r := New[bool, int, int](s.limits)
	r.Require(s.guard)
	for i := range size {
		// Reversal spreads small sets across pages. At 32,768 names
		// every even code hits and its odd neighbor misses.
		k := bits.Reverse16(uint16(i))
		if size == 512 && i >= 256 {
			// Pair 0 with 127 on each page, leaving 126 window holes.
			k--
		}
		h := func(v cove.View[bool, int]) int { return i + v.Value }
		if kind == "code" {
			s.codes[k] = h
			r.Action(h, Code(k))
			s.hit[i], s.miss[i] = Code(k), Code(k+1)
		} else {
			path := fmt.Sprintf("/match/%04x", k)
			s.paths[path] = h
			if kind == "swapped" && k < 1<<15 {
				// Reversing the probe bits spaces sorted paths evenly.
				// Exchange the final two codes as in BenchmarkBuildPaths.
				code := uint16(int(k) * size >> 16)
				if int(code) >= size/2-2 {
					code ^= 1
				}
				s.codes[code] = h
				r.Action(h, Path(path), Code(code))
			} else {
				r.Action(h, Path(path))
			}
			// Incoming path bytes have independent storage.
			s.hit[i], s.miss[i] = Path(strings.Clone(path)), Path(fmt.Sprintf("/match/%04x", k+1))
		}
	}
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	s.table = table
	return s
}

// Preserve the length, shared prefix and distinctness of the input paths.
func invalidNeighbor(n Name) Name {
	b := []byte(n.path)
	b[len(b)-1] |= 0x80
	return Path(string(b))
}

func TestSingleIndexLookup(t *testing.T) {
	for _, kind := range []string{"code", "path"} {
		for _, size := range []int{16, 512, 32768} {
			s := newLookupSet(t, kind, size)
			if s.table.local != nil || s.table.branches != nil || len(s.table.common) != 1 || cap(s.table.common) != 1 {
				t.Fatal("expected only the shared grant check", kind, size)
			}
			if (s.table.codes != nil) != (kind == "code") || (s.table.paths != nil) != (kind == "path") || s.table.pathAliases != nil {
				t.Fatal("unexpected indexes", kind, size)
			}
			check := func(name Name, grant bool, want int, status Status) {
				v := cove.Observe(grant, 1)
				a, sa := s.table.Apply(name, v)
				b, sb := s.byMap(name, v)
				if s.table.ValidName(name) != (status != Invalid) || a != want || sa != status || b != want || sb != status {
					t.Fatal(name, grant, "table", a, sa, "map", b, sb, "want", want, status)
				}
			}
			// Zero and /match/0000 are independent names. The absent
			// index must never fall back to the other spelling.
			if kind == "code" {
				masks := 0 // Singletons and full even-code windows need no bitmap.
				if size == 512 {
					masks = 256
				}
				c := s.table.codes
				if len(c.bitmaps) != masks || c.aliases != nil {
					t.Fatal("code index", size, len(c.bitmaps), c.aliases)
				}
				check(Path("/match/0000"), true, 0, Invalid)
			} else {
				check(Code(0), true, 0, Miss)
			}
			for i := range size {
				check(s.hit[i], true, i+1, Hit)
				check(s.hit[i], false, 0, Denied)
				check(s.miss[i], true, 0, Miss)
				check(s.miss[i], false, 0, Miss)
				if kind == "path" {
					n := invalidNeighbor(s.hit[i])
					check(n, true, 0, Invalid)
					check(n, false, 0, Invalid)
				}
			}
			if n := testing.AllocsPerRun(100, func() {
				s.table.Apply(s.hit[0], cove.Observe(true, 1))
				s.table.Apply(s.hit[size-1], cove.Observe(false, 1))
				s.table.Apply(s.miss[size-1], cove.Observe(true, 1))
			}); n != 0 {
				t.Fatal("prepared lookups", kind, size, n)
			}
		}
	}
}

// Try every occupied origin and every permitted stride independently of
// the builder's gap calculation. Empty leading slots could always be dropped.
func shortestWindow(keys []int) int {
	if len(keys) == 0 {
		return 0
	}
	best := 256
	for _, first := range keys {
	strides:
		for stride := 1; stride <= 256; stride *= 2 {
			width := 1
			for _, k := range keys {
				delta := (k + 256 - first) % 256
				if delta%stride != 0 {
					continue strides
				}
				width = max(width, 1+delta/stride)
			}
			best = min(best, width)
		}
	}
	return best
}

func TestCodeWindows(t *testing.T) {
	// Each high byte selects a different subset, including wraparound,
	// ties for the largest gap, empty pages and unregistered interior slots.
	r := New[bool, int, int](Limits{})
	var want [65536]int
	var kinds [256]byte
	bitmaps := 0
	for hi := range kinds {
		var keys []int
		for bit, lo := range [...]int{254, 0, 4, 255, 63, 64, 128, 192} {
			if hi&(1<<bit) == 0 {
				continue
			}
			keys = append(keys, lo)
			k := 256*hi + lo
			want[k] = k + 1
			r.Action(func(cove.View[bool, int]) int { return k + 1 }, Code(uint16(k)))
		}
		if len(keys) != 0 {
			kinds[hi] = codeWindow
			if shortestWindow(keys) > len(keys) {
				kinds[hi] = codeRank
				bitmaps++
			}
		}
	}
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	c := table.codes
	if len(c.bitmaps) != bitmaps || c.aliases != nil {
		t.Fatal("bitmap and alias storage", len(c.bitmaps), c.aliases)
	}
	for hi, kind := range kinds {
		if p := c.pages[hi]; p.kind != kind {
			t.Fatalf("page %02x got %+v, want kind %d", hi, p, kind)
		}
	}
	for k, value := range want {
		status := Miss
		if value != 0 {
			status = Hit
		}
		if got, s := table.Apply(Code(uint16(k)), cove.Observe(true, 0)); got != value || s != status {
			t.Fatalf("code %04x got %d/%d, want %d/%d", k, got, s, value, status)
		}
	}
}

func TestDirectPlacement(t *testing.T) {
	// Page 1 wraps at stride two. Page 2 mixes one alias and one
	// direct code. Name order must leave the representative unchanged.
	for _, reverse := range []bool{false, true} {
		r := New[bool, int, int](Limits{PathBytes: 2, Depth: 1})
		made, guards := 0, 0
		r.Require(cove.ExprAtom(func(grant bool) bool {
			guards++
			return grant
		}))
		r.Use(func(h Handler[bool, int, int]) Handler[bool, int, int] {
			made++
			id, calls := made, 0
			return func(v cove.View[bool, int]) int {
				calls++
				return 100*id + 10*calls + h(v)
			}
		})
		h := func(v cove.View[bool, int]) int { return v.Value }
		r.Action(h, Path("/p"))
		names := []Name{Code(0x100), Code(0x200), Path("/a"), Code(0x100)}
		if reverse {
			names[0], names[1] = names[1], names[0]
		}
		r.Action(h, names...)
		r.Action(h, Code(0x201), Path("/b"))
		r.Action(h, Code(0x102), Code(0x102))
		r.Action(h, Path("/c"), Code(0x1fe))
		table, err := r.Build()
		if err != nil || made != 5 {
			t.Fatal(err, made)
		}
		c := table.codes
		if len(table.actions) != 5 || len(c.aliases.targets) != 1 || c.pages[1].kind != codeWindow || c.pages[2].kind != codeSplit {
			t.Fatal(len(table.actions), c.aliases.targets, c.pages[1], c.pages[2])
		}
		check := func(n Name, want int) {
			t.Helper()
			if got, status := table.Apply(n, cove.Observe(true, 3)); status != Hit || got != want {
				t.Fatal(n, got, status, want)
			}
		}
		for code, want := range map[uint16]Status{0x200: Denied, 0x201: Denied, 0x202: Miss} {
			if got, status := table.Apply(Code(code), cove.Observe(false, 3)); got != 0 || status != want {
				t.Fatal(code, got, status, want)
			}
		}
		if guards != 2 {
			t.Fatal("guard evaluations", guards)
		}
		check(Code(0x1fe), 513)
		check(Code(0x200), 213)
		check(Path("/p"), 113)
		check(Code(0x201), 313)
		check(Path("/a"), 223)
		check(Code(0x100), 233)
		check(Code(0x102), 413)
		check(Path("/c"), 523)
		check(Path("/b"), 323)
		r.Action(h, Code(0x100))
		if next, err := r.Build(); next != nil || err != ErrRoutes || made != 5 {
			t.Fatal(next, err, made)
		}
		check(Code(0x100), 243)
	}
}

func TestAliasTargetBoundary(t *testing.T) {
	// The last numeric slot takes the largest one-based target.
	// Path-only actions precede it in declaration order and follow it in storage.
	r := New[bool, int, int](Limits{PathBytes: 2, Depth: 1})
	r.Action(func(cove.View[bool, int]) int { return -1 }, Path("/a"))
	r.Action(func(cove.View[bool, int]) int { return -2 }, Path("/z"), Path("/b"))
	r.Action(func(cove.View[bool, int]) int { return 0xfffe }, Code(0xffff), Code(0xfffe))
	for k := range 0xfffe {
		r.Action(func(cove.View[bool, int]) int { return k }, Code(uint16(k)))
	}
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	if targets := table.codes.aliases.targets; len(targets) != 1 || targets[0] != 65535 {
		t.Fatal("last numeric slot", targets)
	}
	for n, want := range map[Name]int{
		Code(0): 0, Code(0xfeff): 0xfeff, Code(0xfffe): 0xfffe, Code(0xffff): 0xfffe,
		Path("/a"): -1, Path("/b"): -2, Path("/z"): -2,
	} {
		if got, status := table.Apply(n, cove.Observe(true, 0)); got != want || status != Hit {
			t.Fatal(n, got, status, want)
		}
	}
}

func TestAllCodesOneAction(t *testing.T) {
	r := New[bool, int, int](Limits{})
	names := make([]Name, 65536)
	for i := range names {
		names[i] = Code(^uint16(i))
	}
	r.Action(func(v cove.View[bool, int]) int { return v.Value }, names...)
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	a := table.codes.aliases
	if len(a.targets) != 65535 || len(a.pairs) != 256 || len(a.bitmaps) != 0 || len(table.codes.bitmaps) != 0 {
		t.Fatal(len(a.targets), len(a.pairs), len(a.bitmaps), len(table.codes.bitmaps))
	}
	for i, n := range names {
		if got, status := table.Apply(n, cove.Observe(true, i)); got != i || status != Hit {
			t.Fatal(i, got, status)
		}
	}
}

func TestCodeCutover(t *testing.T) {
	// The least code is direct. The remaining window begins at 1.
	// Even one internal hole needs a bitmap to keep the targets dense.
	for _, missing := range []int{0, 1, 5, 6} {
		r := New[bool, int, int](Limits{})
		var names []Name
		for lo := 255; lo >= 0; lo-- {
			if lo >= 192 && lo < 192+2*missing && lo%2 == 0 {
				continue
			}
			names = append(names, Code(uint16(0xff00+lo)))
		}
		made := 0
		r.Use(func(h Handler[bool, int, int]) Handler[bool, int, int] {
			made++
			return h
		})
		h := func(cove.View[bool, int]) int { return 1 }
		r.Action(h, append(names, names[0])...)
		table, err := r.Build()
		if err != nil || made != 1 {
			t.Fatal(err, made)
		}
		a := table.codes.aliases
		if len(a.pairs) != 1 || (a.pairs[0].aliases.kind == codeWindow) != (missing == 0) || len(a.targets) != 255-missing {
			t.Fatal(missing, a.pairs, len(a.targets))
		}
		for lo := range 256 {
			want := Miss
			if lo < 192 || lo >= 192+2*missing || lo%2 != 0 {
				want = Hit
			}
			if _, s := table.Apply(Code(uint16(0xff00+lo)), cove.Observe(true, 0)); s != want {
				t.Fatal(missing, lo, s, want)
			}
		}
		r.Action(h, names[0])
		if next, err := r.Build(); next != nil || err != ErrRoutes || made != 1 {
			t.Fatal(next, err, made)
		}
	}
}

func newSplitSet(t testing.TB, r *Routes[bool, int, int]) (*lookupSet, []Name) {
	t.Helper()
	s := &lookupSet{
		guard: cove.ExprAtom(func(grant bool) bool { return grant }),
		codes: make(map[uint16]Handler[bool, int, int], 3072),
	}
	r.Require(s.guard)
	var aliases []Name
	// Each high byte needs two different bitmaps with hits in all four words.
	for hi := range 256 {
		for _, lo := range [...]int{0, 65, 128, 195} {
			k := uint16(hi*256 + lo)
			last := k | 63
			h := func(v cove.View[bool, int]) int { return int(k) + v.Value }
			s.codes[k], s.codes[k+1], s.codes[last] = h, h, h
			r.Action(h, Code(last), Code(k), Code(k+1))
			s.hit = append(s.hit, Code(k))
			aliases = append(aliases, Code(k+1), Code(last))
			s.miss = append(s.miss, Code(k+2))
		}
	}
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	s.table = table
	return s, aliases
}

func TestSplitCodeRanks(t *testing.T) {
	r := New[bool, int, int](Limits{})
	made := 0
	r.Use(func(h Handler[bool, int, int]) Handler[bool, int, int] {
		made++
		return h
	})
	s, aliases := newSplitSet(t, r)
	if made != 1024 || len(s.codes) != 3072 {
		t.Fatal(made, len(s.codes))
	}
	table := s.table
	c := table.codes
	if len(c.bitmaps) != 256 || len(c.aliases.bitmaps) != 256 || len(c.aliases.targets) != 2048 {
		t.Fatal(len(c.bitmaps), len(c.aliases.bitmaps), len(c.aliases.targets))
	}
	v := cove.Observe(true, 1)
	for k := range 65536 {
		name := Code(uint16(k))
		for _, grant := range []bool{false, true} {
			view := cove.Observe(grant, 1)
			got, status := table.Apply(name, view)
			if want, outcome := s.byMap(name, view); got != want || status != outcome {
				t.Fatal(k, grant, got, status, want, outcome)
			}
		}
	}
	for i, n := range s.hit {
		for _, name := range []Name{n, aliases[2*i], aliases[2*i+1]} {
			if got, status := table.Apply(name, v); got != int(n.code)+1 || status != Hit {
				t.Fatal(n, name, got, status)
			}
		}
		if _, status := table.Apply(s.miss[i], v); status != Miss {
			t.Fatal(s.miss[i], status)
		}
	}
	if n := testing.AllocsPerRun(100, func() {
		table.Apply(Code(0xff00), v)
		table.Apply(Code(0xffff), v)
		table.Apply(Code(0xfffe), v)
	}); n != 0 {
		t.Fatal("split lookup allocations", n)
	}
	// A shared extra code across distinct declarations is a conflict,
	// even when their representatives are distinct.
	r.Action(func(cove.View[bool, int]) int { return 0 }, Code(2), Code(63))
	if next, err := r.Build(); next != nil || err != ErrRoutes || made != 1024 {
		t.Fatal(next, err, made)
	}
}

func TestPathSuffix(t *testing.T) {
	// A wrapping page puts a, b, c in that slot order. Only d and e
	// lack codes. Each string lists the owners in sorted path order.
	for _, tc := range []struct {
		owners string
		suffix bool
	}{
		{"abc", true},
		{"bc", true},
		{"bced", true},
		{"ed", true},
		{"ab", false},     // A prefix of the numeric slots.
		{"aced", false},   // A gap.
		{"cbed", false},   // The right slots in the wrong order.
		{"bdec", false},   // A new slot before the final alias.
		{"cced", false},   // Two paths for one numeric action.
		{"cded", false},   // Two paths for one uncoded action.
		{"abcedd", false}, // More paths than slots.
	} {
		names := [5][]Name{{Code(0x1fe)}, {Code(0x100), Code(0x200)}, {Code(0x102)}}
		for i, owner := range tc.owners {
			p := Path(fmt.Sprintf("/%d", i))
			names[owner-'a'] = append(names[owner-'a'], p, p)
		}
		r := New[int, int, int](Limits{PathBytes: 2, Depth: 1})
		r.Use(func(h Handler[int, int, int]) Handler[int, int, int] {
			calls := 0
			return func(v cove.View[int, int]) int {
				calls++
				return 10*h(v) + calls
			}
		})
		for i := len(names) - 1; i >= 0; i-- {
			if len(names[i]) == 0 {
				continue
			}
			g := r.Group()
			g.Require(cove.ExprAtom(func(owner int) bool { return owner == i }))
			g.Action(func(cove.View[int, int]) int { return i }, names[i]...)
		}
		table, err := r.Build()
		if err != nil || (table.pathAliases == nil) != tc.suffix || len(table.paths) != len(tc.owners) {
			t.Fatal(tc, err, table)
		}
		for i, ns := range names {
			for j, n := range ns {
				if got, status := table.Apply(n, cove.Observe(-1, 0)); status != Denied || got != 0 {
					t.Fatal(tc, n, got, status)
				}
				if got, status := table.Apply(n, cove.Observe(i, 0)); status != Hit || got != 10*i+j+1 {
					t.Fatal(tc, n, got, status)
				}
			}
		}
	}
}

func TestPathRepresentatives(t *testing.T) {
	for _, coded := range []bool{false, true} {
		r := New[bool, int, int](Limits{PathBytes: 2, Depth: 1})
		names := []Name{Path("/z"), Path("/a"), Path("/z")}
		if coded {
			names = append(names, Code(0))
		}
		calls := 0
		r.Action(func(cove.View[bool, int]) int { calls++; return calls }, names...)
		table, err := r.Build()
		if err != nil {
			t.Fatal(err)
		}
		a := table.pathAliases
		if (table.codes != nil) != coded || a == nil || a.words != nil || !slices.Equal(a.targets, []int{1, 0}) {
			t.Fatal(coded, a)
		}
		for i, n := range names {
			if got, status := table.Apply(n, cove.Observe(true, 0)); status != Hit || got != i+1 {
				t.Fatal(n, got, status)
			}
		}
	}
}

func (s *lookupSet) checkNames(t *testing.T, names ...Name) {
	t.Helper()
	for _, n := range names {
		for _, grant := range []bool{false, true} {
			v := cove.Observe(grant, 1)
			got, status := s.table.Apply(n, v)
			if want, outcome := s.byMap(n, v); got != want || status != outcome {
				t.Fatal(n, grant, got, status, want, outcome)
			}
		}
	}
}

func TestPathWindow(t *testing.T) {
	s := newLookupSet(t, "swapped", 1024)
	a := s.table.pathAliases
	// Positions 509 through 512 refer to slots 510, 512, 511, 513.
	if a == nil || a.words != nil || a.base != 509 || !slices.Equal(a.targets, []int{1, 2, 0, 1}) {
		t.Fatal("swapped path interval", a)
	}
	s.checkNames(t, s.hit...)
	s.checkNames(t, s.miss...)
	for code := range s.codes {
		s.checkNames(t, Code(code))
	}
	v := cove.Observe(true, 1)
	paths := s.table.paths
	if n := testing.AllocsPerRun(100, func() {
		s.table.Apply(Path(paths[0]), v)
		s.table.Apply(Path(paths[510]), v)
		s.table.Apply(Path(paths[1023]), v)
	}); n != 0 {
		t.Fatal("path window allocations", n)
	}
}

func TestPathWindowCost(t *testing.T) {
	// Two repeated owners delimit the interval. Moving the second
	// repeat one step past the tie should switch back to ranks.
	for _, size := range []int{64, 65} {
		words := (size + 63) / 64
		tie := 2 + 2*words
		for width := tie - 1; width <= tie+1; width++ {
			paths := make([]literal, size)
			owner := -1
			for i := range paths {
				if i != 1 && i != width-1 {
					owner++
				}
				paths[i] = literal{fmt.Sprintf("/%02d", i), owner}
			}
			_, a, err := indexPaths(paths, make([]int, size-2), 0)
			if err != nil || a == nil {
				t.Fatal(size, width, err)
			}
			if width <= tie {
				if a.words != nil || len(a.targets) != width {
					t.Fatal("interval", size, width, a)
				}
			} else if len(a.words) != words || len(a.targets) != 2 {
				t.Fatal("ranks", size, width, a)
			}
			for i, p := range paths {
				if got := a.slot(i); got != p.action+1 {
					t.Fatal(size, width, i, got, p.action+1)
				}
			}
		}
	}
}

// The first word contains only aliases to numeric actions, the second
// only direct paths. Later words mix both ranks and both kinds of target.
func newPathSet(t testing.TB) (*lookupSet, []Name) {
	t.Helper()
	s := &lookupSet{
		guard:  cove.ExprAtom(func(grant bool) bool { return grant }),
		limits: Limits{PathBytes: 7, Depth: 2},
		codes:  make(map[uint16]Handler[bool, int, int]),
		paths:  make(map[string]Handler[bool, int, int]),
	}
	r := New[bool, int, int](s.limits)
	r.Require(s.guard)
	var aliases []Name
	path := func(i int) string { return fmt.Sprintf("/p/%04x", i) }
	for i := 511; i >= 0; i-- {
		x, y := 2*i, 2*i+1
		if i < 64 {
			x, y = 64+i, i
		}
		p, q := path(2*x), path(2*y)
		h := func(v cove.View[bool, int]) int { return i + v.Value }
		s.paths[p] = h
		if i%4 == 0 || i < 64 {
			k := uint16(i)
			g := func(v cove.View[bool, int]) int { return 512 + i + v.Value }
			s.codes[k], s.paths[q] = g, g
			r.Action(g, Path(q), Code(k))
			r.Action(h, Path(p))
		} else {
			s.paths[q] = h
			r.Action(h, Path(q), Path(p), Path(q))
		}
		s.hit = append(s.hit, Path(strings.Clone(p)))
		aliases = append(aliases, Path(strings.Clone(q)))
		s.miss = append(s.miss, Path(path(2*x+1)))
	}
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	s.table = table
	return s, aliases
}

func TestPathRanks(t *testing.T) {
	s, aliases := newPathSet(t)
	table := s.table
	a := table.pathAliases
	if a == nil || len(a.targets) != len(aliases) || len(a.words) != 16 || len(table.paths) != len(s.paths) {
		t.Fatal("path index shape", a)
	}
	v := cove.Observe(true, 1)
	// Interpret the sorted declarations by remembering the actions already
	// seen. Each handler's result identifies a distinct action.
	seen := make(map[int]bool)
	for _, h := range s.codes {
		seen[h(v)] = true
	}
	prior := 0
	for i, p := range table.paths {
		id := s.paths[p](v)
		w := a.words[i/64]
		if (w.mask&(1<<(i%64)) != 0) != seen[id] || i%64 == 0 && w.before != prior {
			t.Fatal("wrong rank", i, p, w)
		}
		slot := a.slot(i)
		if seen[id] {
			if slot < 1 || slot > len(seen) || slot != a.targets[prior] {
				t.Fatal("alias must refer back", i, slot, len(seen))
			}
			prior++
		} else {
			if slot != len(seen)+1 {
				t.Fatal("first path must open the next slot", i, slot, len(seen))
			}
			seen[id] = true
		}
	}
	s.checkNames(t, s.hit...)
	s.checkNames(t, aliases...)
	s.checkNames(t, s.miss...)
	if n := testing.AllocsPerRun(100, func() {
		table.Apply(s.hit[0], v)
		table.Apply(aliases[0], v)
		table.Apply(aliases[511], v)
	}); n != 0 {
		t.Fatal("path lookup allocations", n)
	}
}

func (s *lookupSet) benchmark(b *testing.B, label string, names []Name) {
	// Each list has a power-of-two length. Use the same probes in both loops.
	mask := len(names) - 1
	v := cove.Observe(true, 1)
	b.Run(label+"/table", func(b *testing.B) {
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			s.table.Apply(names[i&mask], v)
			i++
		}
	})
	b.Run(label+"/map", func(b *testing.B) {
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			s.byMap(names[i&mask], v)
			i++
		}
	})
}

func BenchmarkDispatch(b *testing.B) {
	for _, kind := range []string{"code", "path"} {
		for _, size := range []int{16, 512, 32768} {
			s := newLookupSet(b, kind, size)
			prefix := fmt.Sprintf("%s/%d/", kind, size)
			s.benchmark(b, prefix+"hit", s.hit)
			s.benchmark(b, prefix+"miss", s.miss)
			if kind == "path" && size == 32768 {
				invalid := make([]Name, size)
				for i, n := range s.hit {
					invalid[i] = invalidNeighbor(n)
				}
				s.benchmark(b, prefix+"invalid", invalid)
			}
		}
	}
	s := newLookupSet(b, "swapped", 1024)
	s.benchmark(b, "swapped/1024/hit", s.hit)
	s, aliases := newSplitSet(b, New[bool, int, int](Limits{}))
	s.benchmark(b, "split/1024/direct", s.hit)
	s.benchmark(b, "split/1024/alias", aliases)
	s.benchmark(b, "split/1024/miss", s.miss)
	s, aliases = newPathSet(b)
	s.benchmark(b, "paths/1024/direct", s.hit)
	s.benchmark(b, "paths/1024/alias", aliases)
	s.benchmark(b, "paths/1024/miss", s.miss)
}
