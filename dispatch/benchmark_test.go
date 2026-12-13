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

// Vary just the empty groups between a reservation and 1,024 siblings.
// Each sibling gets its own guard after the common root guard.
func BenchmarkBuildDepth(b *testing.B) {
	for _, depth := range []int{0, 32, 1024} {
		b.Run("empty="+strconv.Itoa(depth), func(b *testing.B) {
			r := dispatch.New[bool, int, int](dispatch.Limits{})
			r.Require(cove.ExprAtom(func(granted bool) bool { return granted }))
			owner := r.Group()
			owner.ReserveBits(0, 6)
			parent := owner
			for range depth {
				parent = parent.Group()
			}
			for i := range 1024 {
				g := parent.Group()
				g.Require(cove.ExprTrue[bool]())
				g.Action(body, dispatch.Code(uint16(i)))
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

// Hold the group tree, actions and checks fixed. Only the declaration
// sites change. Equal callbacks on different children remain distinct.
func inheritedRoutes(site string) *routes {
	r := dispatch.New[bool, int, int](dispatch.Limits{})
	grant := cove.ExprAtom(func(granted bool) bool { return granted })
	positive := cove.ExprAtom(func(v cove.View[bool, int]) bool { return v.Value > 0 })
	wrap := func(h handler) handler { return h }
	if site == "root" || site == "split" {
		r.Require(grant)
		r.Use(wrap)
	}
	if site == "root" {
		r.RequireView(positive)
	}
	branches := [2]*routes{r.Group(), r.Group()}
	if site == "branches" || site == "paired" {
		for _, branch := range branches {
			branch.Require(grant)
			branch.Use(wrap)
			if site == "paired" {
				branch.RequireView(positive)
			}
		}
	}
	for i := range 1024 {
		g := branches[i%2].Group()
		if site == "children" {
			g.Require(grant)
			g.Use(wrap)
		}
		if site != "root" && site != "paired" {
			g.RequireView(positive)
		}
		g.Action(body, dispatch.Code(uint16(i)))
	}
	return r
}

func BenchmarkBuildInheritance(b *testing.B) {
	for _, site := range []string{"root", "split", "paired", "branches", "children"} {
		b.Run(site, func(b *testing.B) {
			r := inheritedRoutes(site)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := r.Build(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkGuards(b *testing.B) {
	for _, site := range []string{"root", "split", "paired", "branches", "children"} {
		table, err := inheritedRoutes(site).Build()
		if err != nil {
			b.Fatal(err)
		}
		for _, probe := range []struct {
			name string
			view cove.View[bool, int]
			want dispatch.Status
		}{
			{"hit", cove.Observe(true, 1), dispatch.Hit},
			{"denyGrant", cove.Observe(false, 1), dispatch.Denied},
			{"denyBody", cove.Observe(true, 0), dispatch.Denied},
		} {
			b.Run(site+"/"+probe.name, func(b *testing.B) {
				for i := range 1024 {
					if _, st := table.Apply(dispatch.Code(uint16(i)), probe.view); st != probe.want {
						b.Fatal(i, st)
					}
				}
				b.ReportAllocs()
				i := uint16(0)
				for b.Loop() {
					table.Apply(dispatch.Code(i&1023), probe.view)
					i++
				}
			})
		}
	}
}
