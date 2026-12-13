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

// Hold action count, depth and constructor work fixed. Codes avoid path sorting.
func BenchmarkBuildGroups(b *testing.B) {
	const actions = 1024
	for _, count := range []int{1, 32, actions} {
		b.Run("groups="+strconv.Itoa(count), func(b *testing.B) {
			r := dispatch.New[bool, int, int](dispatch.Limits{})
			r.Require(cove.ExprAtom(func(granted bool) bool { return granted }))
			groups := make([]*routes, count)
			for i := range groups {
				g := r.Group()
				g.Require(cove.ExprTrue[bool]())
				g.Use(func(h handler) handler { return h })
				groups[i] = g
			}
			for i := range actions {
				groups[i%count].Action(body, dispatch.Code(uint16(i)))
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
