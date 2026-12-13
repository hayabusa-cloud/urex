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

// Keep every slot occupied at each checkpoint. The oldest key leaves
// and its replacement needs that slot before the old loan ends.
func turnover(t testing.TB, slots int) func() {
	t.Helper()
	r, err := interest.NewReceiver(slots, 2)
	if err != nil {
		t.Fatal(err)
	}
	pos := interest.Position{Generation: 1, Revision: 1}
	var buf [2]byte
	enter := func(k uint64) {
		buf = [2]byte{byte(k), byte(k >> 8)}
		e := interest.Event{Kind: interest.Enter, Position: pos, Key: k, Observation: k}
		for i := range buf {
			e.Data = buf[i : i+1]
			if err := r.ApplyPart(e, i, len(buf)); err != nil {
				t.Fatal(err)
			}
		}
	}
	publish := func() {
		if err := r.Apply(interest.Event{Kind: interest.Checkpoint, Position: pos}); err != nil {
			t.Fatal(err)
		}
	}
	for k := range slots {
		enter(uint64(k + 1))
	}
	publish()
	return func() {
		old := pos.Revision
		pos.Revision++
		obs, data, ok := r.Lookup(old)
		if !ok || obs != old || len(data) != 2 {
			t.Fatal("missing published row")
		}
		if err := r.Apply(interest.Event{Kind: interest.Leave, Position: pos, Key: old, Observation: obs}); err != nil {
			t.Fatal(err)
		}
		enter(old + uint64(slots))
		if data[0] != byte(old) || data[1] != byte(old>>8) {
			t.Fatal("borrow overwritten")
		}
		publish()
	}
}

func TestReceiverTurnoverAllocations(t *testing.T) {
	for _, slots := range []int{1, 64, 4096} {
		if got := testing.AllocsPerRun(100, turnover(t, slots)); got != 0 {
			t.Fatal(slots, got)
		}
	}
}

func BenchmarkReceiverTurnover(b *testing.B) {
	for _, slots := range []int{1, 64, 4096} {
		b.Run(fmt.Sprintf("slots=%d", slots), func(b *testing.B) {
			step := turnover(b, slots)
			b.ReportAllocs()
			for b.Loop() {
				step()
			}
		})
	}
}
