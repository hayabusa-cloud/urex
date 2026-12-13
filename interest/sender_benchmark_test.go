// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"fmt"
	"maps"
	"testing"

	"code.hybscloud.com/locus"
)

func projectionSpace(t testing.TB, n int) (world, []locus.ID) {
	t.Helper()
	space, err := locus.New(locus.Config{Dimensions: 2, Entities: n, Subscriptions: 1, Snapshots: 1, Writers: 1})
	if err != nil {
		t.Fatal(err)
	}
	region, _ := locus.Rect(-1, -1, 1, 1)
	w := world{space: space, region: region}
	ids := make([]locus.ID, n)
	for i := range ids {
		ids[i] = insert(t, &w, 0)
	}
	return w, ids
}

// Toggle one eligible entity or exchange disjoint halves at fixed geometry.
// Cluster gives every key the same first 16 branch decisions.
func senderCut(t testing.TB, w world, ids []locus.ID, mode string) func() {
	t.Helper()
	var views [2]map[locus.ID]Value
	for i := range views {
		views[i] = make(map[locus.ID]Value)
	}
	for i, id := range ids {
		side := 0
		if mode == "replace" && i >= len(ids)/2 {
			side = 1
		}
		key := uint64(i + 1)
		if mode == "cluster" {
			key <<= 16
		}
		views[side][id] = Value{Key: key}
	}
	s := senderFor(t, &w, len(ids))
	var checkpoint Cut
	var enters, leaves int
	admit := func(o Offer) error {
		switch o.Kind {
		case Checkpoint:
			checkpoint = Cut{o.Revision, o.Spatial}
		case Enter:
			enters++
		case Leave:
			leaves++
		default:
			t.Fatalf("unexpected edit %+v", o)
		}
		return nil
	}
	advance := func() {
		rev := checkpoint.Revision
		w.base, w.history = rev, w.history[:0]
		w.publish(checkpoint.Spatial, views[rev&1])
		enters, leaves = 0, 0
		for checkpoint.Revision == rev {
			if err := s.Step(admit); err != nil {
				t.Fatal(err)
			}
		}
	}
	advance()
	if enters != len(views[0]) || leaves != 0 {
		t.Fatal("incorrect baseline", enters, leaves)
	}
	var arrivals, departures [2]int
	switch mode {
	case "stable":
		views[1] = views[0]
	case "shift", "middle", "cluster", "tail":
		views[1] = maps.Clone(views[0])
		i := 0
		switch mode {
		case "middle":
			i = len(s.inside) / 2
		case "cluster":
			i = min(16, len(s.inside)/2)
		case "tail":
			i = len(s.inside) - 1
		}
		delete(views[1], s.inside[i].id)
		arrivals[0], departures[1] = 1, 1
	case "replace":
		arrivals = [2]int{len(views[0]), len(views[1])}
		departures = [2]int{len(views[1]), len(views[0])}
	}
	return func() {
		side := checkpoint.Revision & 1
		advance()
		if enters != arrivals[side] || leaves != departures[side] {
			t.Fatal("unexpected edits", mode, enters, leaves)
		}
	}
}

func TestSenderChurnAllocations(t *testing.T) {
	for _, mode := range []string{"stable", "shift", "middle", "cluster", "tail", "replace"} {
		w, ids := projectionSpace(t, 64)
		step := senderCut(t, w, ids, mode)
		if got := testing.AllocsPerRun(100, step); got != 0 {
			t.Fatal(mode, got)
		}
	}
}

func BenchmarkSenderUnchangedCut(b *testing.B) {
	for _, visible := range []int{1, 64, 4096} {
		b.Run(fmt.Sprintf("visible=%d", visible), func(b *testing.B) {
			w, ids := projectionSpace(b, visible)
			step := senderCut(b, w, ids, "stable")
			b.ReportAllocs()
			for b.Loop() {
				step()
			}
		})
	}
}

func BenchmarkSenderChurn(b *testing.B) {
	for _, n := range []int{8, 64, 4096} {
		w, ids := projectionSpace(b, n)
		for _, mode := range []string{"shift", "middle", "cluster", "tail", "replace"} {
			b.Run(fmt.Sprintf("%s/members=%d", mode, n), func(b *testing.B) {
				step := senderCut(b, w, ids, mode)
				b.ReportAllocs()
				for b.Loop() {
					step()
				}
			})
		}
	}
}
