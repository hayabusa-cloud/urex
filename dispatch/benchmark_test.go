// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch_test

import (
	"strconv"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/urex/dispatch"
)

func BenchmarkBuild(b *testing.B) {
	for _, layout := range []string{"unreserved", "group", "exact"} {
		b.Run(layout, func(b *testing.B) {
			r := program()
			g := r.Group()
			if layout == "group" {
				g.ReserveBits(0, 6)
				g.ReservePath("/match")
			}
			for i := range 1024 {
				path := "/match/" + strconv.Itoa(i)
				if layout == "exact" {
					g.ReserveBits(uint16(i), 16)
					g.ReservePath(path)
				}
				g.Action(body, dispatch.Code(uint16(i)), dispatch.Path(path))
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := r.Build(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkDispatch(b *testing.B) {
	for _, dense := range []bool{false, true} {
		r := program()
		name := "sparse"
		if dense {
			name = "dense"
			for i := 1; i < 65536; i++ {
				r.Action(body, dispatch.Code(uint16(i)))
			}
		}
		r.Action(body, dispatch.Code(0), dispatch.Path("/match/fill"))
		t, err := r.Build()
		if err != nil {
			b.Fatal(err)
		}
		for kind, n := range map[string]dispatch.Name{"code": dispatch.Code(0), "path": dispatch.Path("/match/fill"), "miss": dispatch.Path("/match")} {
			b.Run(name+"/"+kind, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					t.Apply(n, cove.Observe(true, 1))
				}
			})
		}
	}
	b.Run("direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			body(cove.Observe(true, 1))
		}
	})
}
