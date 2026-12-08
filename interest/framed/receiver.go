// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed

import (
	"io"
	"math"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex/interest"
)

// Receiver publishes the checkpoints of one ordered BinaryStream input.
// Construct one per stream with [NewReceiver] and serialize its calls.
type Receiver struct {
	decoder Decoder
	view    *interest.Receiver
}

// NewReceiver reserves storage for entities with values of at most maxPayload
// bytes each. A value may span several messages and must fit the wire length.
func NewReceiver(entities, maxPayload int) (*Receiver, error) {
	if uint64(maxPayload) > math.MaxUint32 {
		return nil, interest.ErrInvalid
	}
	view, err := interest.NewReceiver(entities, maxPayload)
	if err != nil {
		return nil, err
	}
	return &Receiver{view: view}, nil
}

// Position reports the generation and its last published revision.
func (r *Receiver) Position() interest.Position { return r.view.Position() }

// Lookup borrows a published value until the next checkpoint, reset, input
// error or Finish. A partial replacement preserves the borrow.
func (r *Receiver) Lookup(key uint64) (uint64, []byte, bool) { return r.view.Lookup(key) }

// Consume checks a nonempty fragment's identity and extent at its complete
// header. Its payload spans copy directly into unpublished storage. A marker
// takes effect at message End. The first error invalidates the view and persists.
func (r *Receiver) Consume(c framer.Chunk) error {
	f, ready, err := r.decoder.consume(c, true)
	if err != nil {
		r.view.End()
		return err
	}
	if !ready {
		return nil
	}
	e := interest.Event{Kind: f.Kind, Position: f.Position, Key: f.Key, Observation: f.Observation, Data: f.Data}
	if err := r.view.ApplyPart(e, int(f.Offset), int(f.Total)); err != nil {
		r.decoder.err = err
		return err
	}
	return nil
}

// Finish ends the stream and invalidates both views. A missing message End
// or an incomplete replacement returns io.ErrUnexpectedEOF. A complete edit
// awaiting its checkpoint is discarded. Repeated calls preserve the result.
func (r *Receiver) Finish() error {
	r.view.End()
	if err := r.decoder.Finish(); err != nil {
		return err
	}
	if f := r.decoder.fragment; f.Offset != f.Total {
		r.decoder.err = io.ErrUnexpectedEOF
		return r.decoder.err
	}
	return nil
}
