// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "testing"

var policyObservationSink policyObservation

func BenchmarkPolicyLifecycle(b *testing.B) {
	// Same events and observations, with the result retained. This compares
	// the concrete residual, not Runtime callbacks or a generic interpreter.
	events := [...]policyEvent{policyReserve, policyPublish, policyStop, policySettle, policyPublish, 99}
	b.Run("Residual", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			r := policyVacant
			for _, e := range events {
				r = r.Step(e)
			}
			policyObservationSink = r.Observe()
		}
	})
	b.Run("Direct", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			state := uint8(0)
			for _, e := range events {
				switch e {
				case policyReserve:
					if state == 0 {
						state = 1
					}
				case policyPublish:
					if state == 1 {
						state = 2
					}
				case policyStop:
					if state == 1 || state == 2 {
						state = 3
					}
				case policySettle:
					if state == 3 {
						state = 4
					}
				}
			}
			policyObservationSink = policyObservation{state == 2, state == 3 || state == 4, state == 4}
		}
	})
}

func BenchmarkPolicyCycle(b *testing.B) {
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, Reservations: 1, Budget: Resources{Bytes: 1}})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		policyCycle(p)
	}
}
