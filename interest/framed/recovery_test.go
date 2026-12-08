// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed_test

import (
	"encoding/binary"
	"math"
	"testing"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/framed"
)

// Put a peer marker through the wire decoder and the ordered receiver.
func applyPeerMarker(t *testing.T, d *framed.Decoder, r *interest.Receiver, kind interest.Kind, generation, revision uint64) error {
	t.Helper()
	var wire [framed.HeaderSize]byte
	wire[0] = byte(kind)
	binary.BigEndian.PutUint64(wire[1:9], generation)
	binary.BigEndian.PutUint64(wire[9:17], revision)
	f, ok, err := d.Consume(framer.Chunk{Begin: true, End: true, Length: framed.HeaderSize, Data: wire[:]})
	if err != nil || !ok {
		t.Fatalf("decode marker %d at %d/%d: emitted %t, err %v", kind, generation, revision, ok, err)
	}
	return r.Apply(interest.Event{Kind: f.Kind, Position: f.Position, Key: f.Key, Observation: f.Observation, Data: f.Data})
}

func TestCheckpointAfterAbandonedCut(t *testing.T) {
	const last = math.MaxUint64
	for _, tc := range []struct {
		name                     string
		prior, pending, revision uint64
		reset                    bool
		want                     error
	}{
		{"9/pinned", 9, 12, 12, false, nil},
		{"11/pinned", 11, 12, 12, false, nil},
		{"9/wrong cut", 9, 12, 10, false, interest.ErrSequence},
		{"11/wrong cut", 11, 12, 10, false, interest.ErrSequence},
		{"9/after reset", 9, 12, 10, true, nil},
		{"11/after reset", 11, 12, 10, true, interest.ErrSequence},
		{"last/unchosen", last, 0, last, false, nil},
		{"last/pinned", last, last, last, false, nil},
		{"last/unchosen below floor", last, 0, last - 1, false, interest.ErrSequence},
		{"last/pinned below floor", last, last, last - 1, false, interest.ErrSequence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := interest.NewReceiver(1, 0)
			if err != nil {
				t.Fatal(err)
			}
			var d framed.Decoder
			if err := applyPeerMarker(t, &d, r, interest.Checkpoint, 1, tc.prior); err != nil {
				t.Fatal(err)
			}
			if err := applyPeerMarker(t, &d, r, interest.Reset, 2, 0); err != nil {
				t.Fatal(err)
			}
			if tc.pending != 0 {
				for _, kind := range [...]interest.Kind{interest.Enter, interest.Leave} {
					e := interest.Event{Kind: kind, Position: interest.Position{Generation: 2, Revision: tc.pending}, Key: 1, Observation: 1}
					if err := r.Apply(e); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, _, ok := r.Lookup(1); ok || r.Position() != (interest.Position{Generation: 2}) {
				t.Fatalf("unfinished cut visible at %+v", r.Position())
			}
			generation := uint64(2)
			if tc.reset {
				generation++
				if err := applyPeerMarker(t, &d, r, interest.Reset, generation, 0); err != nil {
					t.Fatal(err)
				}
			}
			if err := applyPeerMarker(t, &d, r, interest.Checkpoint, generation, tc.revision); err != tc.want {
				t.Fatalf("checkpoint %d/%d returned %v, want %v", generation, tc.revision, err, tc.want)
			}
			wantPosition := interest.Position{Generation: generation, Revision: tc.revision}
			if tc.want == nil && r.Position() != wantPosition {
				t.Fatalf("position %+v, want %+v", r.Position(), wantPosition)
			}
		})
	}
}
