// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "testing"

func TestParticipantsForEachUnlocksOnPanic(t *testing.T) {
	var ps Participants[int]
	const first, second Conn = 1, 2
	ps.Add(first, 0)
	ps.Add(second, 0)
	want := new(int)
	func() {
		defer func() {
			if got := recover(); got != want {
				t.Fatalf("recovered %v, want visitor panic", got)
			}
		}()
		ps.ForEach(func(p *Participant[int]) bool {
			if p.Conn() == first {
				return true
			}
			previous := &ps.shards[shardFor(first)].mu
			if previous.Try() {
				previous.Unlock()
			} else {
				t.Error("previous shard still locked during next visit")
			}
			panic(want)
		})
	}()
	current := &ps.shards[shardFor(second)].mu
	if !current.Try() {
		t.Fatal("visitor's shard still locked after recovery")
	}
	current.Unlock()
}
