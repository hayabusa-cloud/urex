// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch_test

import (
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/urex/dispatch"
)

func TestCodeSpace(t *testing.T) {
	r := program()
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
			if _, got := tbl.Apply(name, cove.Observe(true, 1)); got != status {
				t.Fatal(name, got, status)
			}
			if n := testing.AllocsPerRun(50, func() { tbl.Apply(name, cove.Observe(true, 1)) }); n != 0 {
				t.Fatal(name, n)
			}
		}
	}
}
