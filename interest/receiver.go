// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest

import "math"

// The staged row holds the identity, total length and destination bank.
type partialValue struct {
	kind Kind
	row  int
	next int
}

// Receiver publishes complete checkpoints from a single ordered sequence of events.
// Use a fresh receiver per observer. Serialize calls and do not copy a live receiver.
type Receiver struct {
	generation        uint64
	lastRevision      uint64 // Last published checkpoint across all generations.
	pendingRevision   uint64 // Zero between cuts. All edits in one cut carry the same revision.
	highest           uint64
	published, staged int // One root for readers and one for edits.
	rows              []receiverRow
	free              int
	storage           []byte
	stride            int
	part              partialValue
	hasCheckpoint     bool // The current generation has published a view.
	ended             bool
}

// NewReceiver reserves two payload slots per entity so that incomplete changes
// preserve every published value. A zero payload bound permits empty values.
// Checkpoints and resets take constant work. Lookups visit at most 65 rows.
func NewReceiver(entities, maxPayload int) (*Receiver, error) {
	if !fitsTable[receiverRow](entities, 1) || maxPayload < 0 ||
		maxPayload != 0 && entities > math.MaxInt/2/maxPayload {
		return nil, ErrInvalid
	}
	return &Receiver{generation: 1, rows: make([]receiverRow, 0, entities),
		storage: make([]byte, entities*2*maxPayload), stride: maxPayload}, nil
}

// Position reports the current generation and its last published revision.
// Revision zero means this generation has no published view.
func (r *Receiver) Position() Position {
	if !r.hasCheckpoint {
		return Position{Generation: r.generation}
	}
	return Position{Generation: r.generation, Revision: r.lastRevision}
}

func (r *Receiver) bytes(i int, e *entry) []byte {
	base := (2*(i-1) + e.bank()) * r.stride
	end := base + e.length()
	return r.storage[base:end:end]
}

// Lookup returns an observation number and read-only bytes borrowed until
// the next checkpoint, reset or End. A partial replacement leaves them intact.
func (r *Receiver) Lookup(key uint64) (uint64, []byte, bool) {
	if key == 0 {
		return 0, nil, false
	}
	i, _, _ := r.find(r.published, r.lastRevision, key)
	if i == 0 {
		return 0, nil, false
	}
	e := r.rows[i-1].at(r.lastRevision)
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
		r.published, r.staged, r.free = 0, 0, 0
		r.rows = r.rows[:0]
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
		row := &r.rows[p.row-1].current
		if e.Kind != p.kind || e.Key != row.key || e.Observation != row.observation || total != row.length() || offset != p.next {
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
		// Advancing the reader to this cut exposes every staged link and bank.
		r.published, r.lastRevision = r.staged, e.Revision
		r.pendingRevision, r.hasCheckpoint = 0, true
		return nil
	}
	r.pendingRevision = e.Revision
	if e.Key == 0 || e.Observation == 0 {
		return ErrSequence
	}
	i, parent, side := r.find(r.staged, e.Revision, e.Key)
	switch e.Kind {
	case Enter:
		if i != 0 || e.Observation <= r.highest {
			return ErrSequence
		}
		i = r.insert(parent, side)
		if i == 0 {
			return ErrLimit
		}
		r.highest = e.Observation
	case Update, Leave:
		if i == 0 || r.rows[i-1].current.observation != e.Observation {
			return ErrSequence
		}
		if e.Kind == Leave {
			if total != 0 {
				return ErrSequence
			}
			r.remove(i, parent, side)
			return nil
		}
	default:
		return ErrSequence
	}
	if total > r.stride {
		return ErrLimit
	}
	// Even after its old key leaves, the published bank at this slot is borrowed.
	s := r.edit(i)
	s.current.key, s.current.observation = e.Key, e.Observation
	s.current.span = 2*total + (1 - s.before.bank())
	r.writePart(i, e, 0)
	return nil
}

func (r *Receiver) writePart(i int, e Event, offset int) {
	row := &r.rows[i-1].current
	copy(r.bytes(i, row)[offset:], e.Data)
	next := offset + len(e.Data)
	if next == row.length() {
		r.part = partialValue{}
	} else {
		r.part = partialValue{kind: e.Kind, row: i, next: next}
	}
}
