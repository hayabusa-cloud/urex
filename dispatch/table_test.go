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

func TestCodeSpace(t *testing.T) {
	// One preceding path makes the last action number exceed the code space.
	r := program()
	r.Action(body, dispatch.Path("/x"))
	for i := range 65536 {
		r.ReserveBits(uint16(i), 16)
		r.Action(func(cove.View[bool, int]) int { return i }, dispatch.Code(uint16(i)))
	}
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 65536 {
		if got, status := table.Apply(dispatch.Code(uint16(i)), cove.Observe(true, 0)); got != i || status != dispatch.Hit {
			t.Fatal(i, got, status)
		}
	}
	if got, status := table.Apply(dispatch.Path("/x"), cove.Observe(true, -1)); got != -1 || status != dispatch.Hit {
		t.Fatal(got, status)
	}
}

func TestWrappedAliases(t *testing.T) {
	r := program()
	made := 0
	r.Use(func(h handler) handler {
		made++
		calls := 0
		return func(v cove.View[bool, int]) int { calls++; return calls + h(v) }
	})
	r.Action(body, dispatch.Code(254), dispatch.Code(0), dispatch.Code(4), dispatch.Path("/x"), dispatch.Code(0))
	table, err := r.Build()
	if err != nil || made != 1 {
		t.Fatal(err, made)
	}
	for _, k := range []uint16{255, 2, 6, 256} {
		if _, status := table.Apply(dispatch.Code(k), cove.Observe(true, 0)); status != dispatch.Miss {
			t.Fatal(k, status)
		}
	}
	for i, n := range []dispatch.Name{dispatch.Code(0), dispatch.Path("/x"), dispatch.Code(254), dispatch.Code(4)} {
		if got, status := table.Apply(n, cove.Observe(true, 0)); got != i+1 || status != dispatch.Hit {
			t.Fatal(n, got, status)
		}
	}
	r.Action(body, dispatch.Code(2), dispatch.Code(254))
	if next, err := r.Build(); next != nil || err != dispatch.ErrRoutes || made != 1 {
		t.Fatal(next, err, made)
	}
}

func TestLiteralPathBoundary(t *testing.T) {
	// Both the direct path and its alias reach the byte and depth limits.
	r := dispatch.New[bool, int, int](dispatch.Limits{PathBytes: 6, Depth: 2})
	checks := 0
	r.Require(expr.Atom(func(grant bool) bool { checks++; return grant }))
	r.Action(body, dispatch.Path("/a/..."), dispatch.Path("/a/..Z"))
	table, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}

	check := func(name dispatch.Name, grant bool, want dispatch.Status, result, calls int) {
		t.Helper()
		checks = 0
		got, st := table.Apply(name, cove.Observe(grant, 7))
		if st != want || got != result || checks != calls {
			t.Fatalf("%v grant %t: got %v, %d, %d checks, want %v, %d, %d", name, grant, st, got, checks, want, result, calls)
		}
	}
	// The last byte either completes a literal, makes a valid neighbor,
	// or breaks the grammar. Two dots alone are a forbidden segment.
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-"
	check(dispatch.Path("/a/.."), true, dispatch.Invalid, 0, 0)
	for b := range 256 {
		name := dispatch.Path("/a/.." + string([]byte{byte(b)}))
		valid := strings.IndexByte(alphabet, byte(b)) >= 0
		if table.ValidName(name) != valid {
			t.Fatalf("unexpected validity for final byte %02x", b)
		}
		switch {
		case b == '.' || b == 'Z':
			check(name, true, dispatch.Hit, 7, 1)
			check(name, false, dispatch.Denied, 0, 1)
		case valid:
			check(name, true, dispatch.Miss, 0, 0)
			check(name, false, dispatch.Miss, 0, 0)
		default:
			check(name, true, dispatch.Invalid, 0, 0)
			check(name, false, dispatch.Invalid, 0, 0)
		}
	}
}

func TestLiteralPaths(t *testing.T) {
	r := program()
	r.ReserveBits(0, 0)
	r.ReservePath("/")
	g := r.Group()
	g.ReservePath("/match")
	g.Action(body, dispatch.Path("/match/x"))
	r.Action(body, dispatch.Path("/matches"), dispatch.Path("/Z-9_."), dispatch.Code(256))
	tbl, err := r.Build()
	if err != nil {
		t.Fatal(err)
	}
	for status, names := range map[dispatch.Status][]dispatch.Name{
		dispatch.Invalid: {{}, dispatch.Path("/"), dispatch.Path(""), dispatch.Path("/x/"), dispatch.Path("/.."), dispatch.Path("/a/."), dispatch.Path("/%20"), dispatch.Path("/ñ"), dispatch.Path("/a//b"), dispatch.Path("/x/y/z"), dispatch.Path("/1234567890123456"), dispatch.Path("a"), dispatch.Path("/*")},
		dispatch.Miss:    {dispatch.Path("/match"), dispatch.Path("/MATCH/x"), dispatch.Code(0), dispatch.Code(257)},
		dispatch.Hit:     {dispatch.Path("/matches"), dispatch.Path("/match/x"), dispatch.Path("/Z-9_."), dispatch.Code(256)},
	} {
		for _, name := range names {
			if tbl.ValidName(name) != (status != dispatch.Invalid) {
				t.Fatal("name grammar", name, status)
			}
			if _, got := tbl.Apply(name, cove.Observe(true, 1)); got != status {
				t.Fatal(name, got, status)
			}
			if n := testing.AllocsPerRun(50, func() { tbl.Apply(name, cove.Observe(true, 1)) }); n != 0 {
				t.Fatal(name, n)
			}
		}
	}
}
