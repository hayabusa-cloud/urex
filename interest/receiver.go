// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import "math"

type entry struct {
	key, observation uint64
	length           int
	bank             int
}

// Receiver publishes complete checkpoints from a single ordered sequence of events.
// Construct a fresh receiver per observer and serialize all calls.
type Receiver struct {
	pos               Position
	revision, highest uint64
	published, staged []entry
	storage           []byte
	stride            int
	ended             bool
}

// NewReceiver reserves two payload slots per entity so that incomplete changes
// preserve every published value. A zero payload bound permits empty values.
func NewReceiver(entities, maxPayload int) (*Receiver, error) {
	if !fitsTable[entry](entities, 2) || maxPayload < 0 ||
		maxPayload != 0 && entities > math.MaxInt/2/maxPayload {
		return nil, ErrInvalid
	}
	return &Receiver{pos: Position{Generation: 1}, published: make([]entry, entities),
		staged: make([]entry, entities), storage: make([]byte, entities*2*maxPayload),
		stride: maxPayload}, nil
}

// Position reports the last published checkpoint. Revision zero means no view.
func (r *Receiver) Position() Position { return r.pos }

func entryIndex(set []entry, key uint64) int {
	for i := range set {
		if set[i].key == key {
			return i
		}
	}
	return -1
}

func (r *Receiver) bytes(i int, e entry) []byte {
	base := (2*i + e.bank) * r.stride
	return r.storage[base : base+e.length : base+e.length]
}

// Lookup returns an observation number and read-only bytes borrowed until
// the next checkpoint, reset or End. A partial replacement leaves them intact.
func (r *Receiver) Lookup(key uint64) (uint64, []byte, bool) {
	if key == 0 {
		return 0, nil, false
	}
	i := entryIndex(r.published, key)
	if i < 0 {
		return 0, nil, false
	}
	e := r.published[i]
	return e.observation, r.bytes(i, e), true
}

// End invalidates both views and releases the receiver's storage.
func (r *Receiver) End() {
	*r = Receiver{ended: true}
}

// Apply consumes one event, copying any value before returning. A malformed
// or over-capacity event ends the sequence and invalidates the receiver.
func (r *Receiver) Apply(e Event) error {
	if r.ended {
		return ErrClosed
	}
	if err := r.apply(e); err != nil {
		r.End()
		return err
	}
	return nil
}

func (r *Receiver) apply(e Event) error {
	anonymous := e.Key == 0 && e.Observation == 0 && len(e.Data) == 0
	if e.Kind == Reset {
		if !anonymous || e.Revision != 0 || e.Generation == 0 || e.Generation != r.pos.Generation+1 {
			return ErrSequence
		}
		clear(r.published)
		clear(r.staged)
		r.pos, r.revision, r.highest = e.Position, 0, 0
		return nil
	}
	if e.Generation != r.pos.Generation || e.Revision == 0 ||
		r.pos.Revision != 0 && e.Revision != r.pos.Revision+1 ||
		r.revision != 0 && e.Revision != r.revision {
		return ErrSequence
	}
	r.revision = e.Revision
	if e.Kind == Checkpoint {
		if !anonymous {
			return ErrSequence
		}
		copy(r.published, r.staged)
		r.pos, r.revision = e.Position, 0
		return nil
	}
	if e.Key == 0 || e.Observation == 0 {
		return ErrSequence
	}
	i := entryIndex(r.staged, e.Key)
	switch e.Kind {
	case Enter:
		if i >= 0 || e.Observation <= r.highest {
			return ErrSequence
		}
		i = entryIndex(r.staged, 0)
		if i < 0 {
			return ErrLimit
		}
		r.highest = e.Observation
	case Update, Leave:
		if i < 0 || r.staged[i].observation != e.Observation {
			return ErrSequence
		}
		if e.Kind == Leave {
			if len(e.Data) != 0 {
				return ErrSequence
			}
			r.staged[i] = entry{}
			return nil
		}
	default:
		return ErrSequence
	}
	if len(e.Data) > r.stride {
		return ErrLimit
	}
	// Even after its old key leaves, the published bank at this slot is borrowed.
	row := entry{e.Key, e.Observation, len(e.Data), 1 - r.published[i].bank}
	copy(r.bytes(i, row), e.Data)
	r.staged[i] = row
	return nil
}
