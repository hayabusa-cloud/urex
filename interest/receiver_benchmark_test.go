// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest_test

import (
	"fmt"
	"testing"

	"code.hybscloud.com/urex/interest"
)

func BenchmarkReceiverCheckpoint(b *testing.B) {
	for _, slots := range []int{1, 4096} {
		for _, updates := range []int{0, 1} {
			b.Run(fmt.Sprintf("slots=%d/updates=%d", slots, updates), func(b *testing.B) {
				r, err := interest.NewReceiver(slots, 1)
				if err != nil {
					b.Fatal(err)
				}
				pos := interest.Position{Generation: 1, Revision: 1}
				edit := interest.Event{Kind: interest.Enter, Position: pos, Key: 1, Observation: 1, Data: []byte{0}}
				marker := interest.Event{Kind: interest.Checkpoint, Position: pos}
				if err := r.Apply(edit); err != nil {
					b.Fatal(err)
				}
				if err := r.Apply(marker); err != nil {
					b.Fatal(err)
				}
				edit.Kind = interest.Update
				b.ReportAllocs()
				for b.Loop() {
					marker.Revision++
					if updates == 1 {
						edit.Revision = marker.Revision
						edit.Data[0]++
						if err := r.Apply(edit); err != nil {
							b.Fatal(err)
						}
					}
					if err := r.Apply(marker); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
