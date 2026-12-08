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

// The staged row holds the identity, total length and destination bank.
type partialValue struct {
	kind Kind
	row  int
	next int
}

// Receiver publishes complete checkpoints from a single ordered sequence of events.
// Construct a fresh receiver per observer and serialize all calls.
type Receiver struct {
	generation        uint64
	lastRevision      uint64 // Last published checkpoint across all generations.
	pendingRevision   uint64 // Zero means no edits await publication and both tables agree.
	highest           uint64
	published, staged []entry
	storage           []byte
	stride            int
	part              partialValue
	hasCheckpoint     bool // The current generation has published a view.
	ended             bool
}

// NewReceiver reserves two payload slots per entity so that incomplete changes
// preserve every published value. A zero payload bound permits empty values.
func NewReceiver(entities, maxPayload int) (*Receiver, error) {
	if !fitsTable[entry](entities, 2) || maxPayload < 0 ||
		maxPayload != 0 && entities > math.MaxInt/2/maxPayload {
		return nil, ErrInvalid
	}
	return &Receiver{generation: 1, published: make([]entry, entities),
		staged: make([]entry, entities), storage: make([]byte, entities*2*maxPayload),
		stride: maxPayload}, nil
}

// Position reports the current generation and its last published revision.
// Revision zero means this generation has no published view.
func (r *Receiver) Position() Position {
	if !r.hasCheckpoint {
		return Position{Generation: r.generation}
	}
	return Position{Generation: r.generation, Revision: r.lastRevision}
}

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
	return r.ApplyPart(e, 0, len(e.Data))
}

// ApplyPart consumes e.Data at offset in a replacement of total bytes. Start
// at offset zero and continue with the same edit and the next unwritten byte.
// An empty span may announce the value. Leave, Checkpoint and Reset have
// zero offset and total. Only a successor reset may interrupt a replacement.
// As with [Receiver.Apply], rejection invalidates the receiver.
func (r *Receiver) ApplyPart(e Event, offset, total int) error {
	if r.ended {
		return ErrClosed
	}
	if err := r.apply(e, offset, total); err != nil {
		r.End()
		return err
	}
	return nil
}

func (r *Receiver) apply(e Event, offset, total int) error {
	if offset < 0 || offset > total || len(e.Data) > total-offset || total != 0 && offset == total {
		return ErrSequence
	}
	anonymous := e.Key == 0 && e.Observation == 0 && total == 0
	if e.Kind == Reset {
		if !anonymous || e.Revision != 0 || e.Generation == 0 || e.Generation != r.generation+1 {
			return ErrSequence
		}
		clear(r.published)
		clear(r.staged)
		r.generation, r.hasCheckpoint = e.Generation, false
		r.pendingRevision, r.highest = 0, 0
		r.part = partialValue{}
		return nil
	}
	if e.Generation != r.generation || e.Revision == 0 || e.Revision < r.lastRevision ||
		r.hasCheckpoint && e.Revision != r.lastRevision+1 ||
		r.pendingRevision != 0 && e.Revision != r.pendingRevision {
		return ErrSequence
	}
	if p := r.part; p.kind != 0 {
		row := r.staged[p.row]
		if e.Kind != p.kind || e.Key != row.key || e.Observation != row.observation || total != row.length || offset != p.next {
			return ErrSequence
		}
		r.writePart(p.row, e, offset)
		return nil
	}
	if offset != 0 {
		return ErrSequence
	}
	if e.Kind == Checkpoint {
		if !anonymous {
			return ErrSequence
		}
		if r.pendingRevision != 0 {
			copy(r.published, r.staged)
			r.pendingRevision = 0
		}
		r.lastRevision, r.hasCheckpoint = e.Revision, true
		return nil
	}
	r.pendingRevision = e.Revision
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
			if total != 0 {
				return ErrSequence
			}
			r.staged[i] = entry{}
			return nil
		}
	default:
		return ErrSequence
	}
	if total > r.stride {
		return ErrLimit
	}
	// Even after its old key leaves, the published bank at this slot is borrowed.
	r.staged[i] = entry{e.Key, e.Observation, total, 1 - r.published[i].bank}
	r.writePart(i, e, 0)
	return nil
}

func (r *Receiver) writePart(i int, e Event, offset int) {
	row := r.staged[i]
	copy(r.bytes(i, row)[offset:], e.Data)
	next := offset + len(e.Data)
	if next == row.length {
		r.part = partialValue{}
	} else {
		r.part = partialValue{kind: e.Kind, row: i, next: next}
	}
}
