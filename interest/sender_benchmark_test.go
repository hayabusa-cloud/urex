// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import (
	"fmt"
	"testing"

	"code.hybscloud.com/locus"
)

func BenchmarkSenderUnchangedCut(b *testing.B) {
	for _, visible := range []int{1, 64, 4096} {
		b.Run(fmt.Sprintf("visible=%d", visible), func(b *testing.B) {
			space, err := locus.New(locus.Config{Dimensions: 2, Entities: visible, Subscriptions: 1, Snapshots: 1, Writers: 1})
			if err != nil {
				b.Fatal(err)
			}
			region, _ := locus.Rect(-1, -1, 1, 1)
			w := &world{space: space, region: region}
			values := make(map[locus.ID]Value, visible)
			for i := range visible {
				values[insert(b, w, 0)] = Value{Key: uint64(i + 1)}
			}
			w.publish(0, values)
			sender := senderFor(b, w, visible)

			var checkpoint Cut
			enters := 0
			admit := func(o Offer) error {
				switch {
				case o.Kind == Checkpoint:
					checkpoint = Cut{o.Revision, o.Spatial}
				case o.Kind == Enter && checkpoint.Revision == 0:
					enters++
				default:
					b.Fatalf("unexpected edit %+v", o)
				}
				return nil
			}
			advance := func() {
				revision := checkpoint.Revision
				for revision == checkpoint.Revision {
					if err := sender.Step(admit); err != nil {
						b.Fatal(err)
					}
				}
			}
			advance()
			if enters != visible {
				b.Fatalf("baseline admitted %d entities, want %d", enters, visible)
			}

			b.ReportAllocs()
			for b.Loop() {
				// The previous cut was released. Reuse its history slot.
				w.base = checkpoint.Revision
				w.history = w.history[:0]
				w.publish(checkpoint.Spatial, values)
				advance()
			}
		})
	}
}
