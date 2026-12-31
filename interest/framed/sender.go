// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed

import (
	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/interest"
)

// Disclosure describes one sealed frame at its admission check. Entity, Key
// and Observation are zero for anonymous controls. Identified means an earlier
// admitted frame on this stream already named the observation.
// A Checkpoint identifies the pinned cut by Position and Spatial. It can
// publish carried values for which this cut issued no Update.
type Disclosure struct {
	Endpoint urex.Endpoint
	interest.Position
	Kind                  interest.Kind
	Entity                locus.ID
	Spatial               locus.Version
	Key, Observation      uint64
	Offset, Length, Total uint32
	Identified            bool
}

// Sender writes one projection to one ordered Framed endpoint. Dedicate the
// peer input to this sequence. Use a single owner for all calls and drive the
// projection exclusively through this sender.
type Sender struct {
	projection *interest.Sender
	output     *urex.Framed
	endpoint   urex.Endpoint
	limit      int
	decide     func(Disclosure) cove.Decision
	offset     uint32
}

// NewSender binds a fresh projection to a live or connecting endpoint.
// maxMessage includes HeaderSize and must fit both the provider's message limit
// and its output budget. The required allow check runs immediately before each
// TrySend. False rejects this disclosure. For temporary backpressure use
// [NewSenderWithDecision]. Keep the decision valid through admission. Call the
// projection's Reset or Close on the owner between steps, outside allow.
func NewSender(projection *interest.Sender, output *urex.Framed, endpoint urex.Endpoint, maxMessage int, allow cove.Req[Disclosure]) (*Sender, error) {
	if allow == nil {
		return nil, interest.ErrInvalid
	}
	return NewSenderWithDecision(projection, output, endpoint, maxMessage, func(d Disclosure) cove.Decision {
		if allow(d) {
			return cove.Permit
		}
		return cove.Reject
	})
}

// NewSenderWithDecision binds a projection as in [NewSender]. Immediately
// before each TrySend, decide must grant [cove.Permit] to send this fragment.
// [cove.Hold] keeps the cut and offset for a fresh decision on retry.
// [cove.Reject] denies the offer and starts recovery unless already recovering.
// Unknown decisions hold. Keep the decision valid through admission and do
// not reenter the sender or change the projection during the check.
func NewSenderWithDecision(projection *interest.Sender, output *urex.Framed, endpoint urex.Endpoint, maxMessage int, decide func(Disclosure) cove.Decision) (*Sender, error) {
	if projection == nil || output == nil || endpoint == (urex.Endpoint{}) || maxMessage < HeaderSize || maxMessage > MaxMessageSize || decide == nil {
		return nil, interest.ErrInvalid
	}
	return &Sender{projection: projection, output: output, endpoint: endpoint, limit: maxMessage, decide: decide}, nil
}

// Step advances the projection and attempts at most one physical frame.
// A nonzero receipt transfers to the caller on success. Observe its result and
// return it once Done and Released, including after a reset or close.
// A final short Written count limits peer publication to checkpoints before
// this frame. The peer can report its published Position to confirm application.
// A zero receipt with nil error means the projection made internal progress.
// On iox.ErrWouldBlock, resume when the source, connection, capacity or
// permission advances. A held offer can still allow internal watch progress.
// A denied reset returns interest.ErrDenied. On a terminal error, close the
// projection to release its source resources and end delivery on the endpoint.
func (s *Sender) Step() (urex.Receipt, error) {
	var receipt urex.Receipt
	err := s.projection.Step(func(o interest.Offer) error {
		if o.Kind == interest.Reset {
			s.offset = 0
		}
		f, last, err := Split(o.Event, s.offset, s.limit)
		if err != nil {
			return err
		}
		receipt, err = s.send(o, f)
		if err != nil {
			return err
		}
		if last {
			s.offset = 0
			return nil
		}
		s.offset += uint32(len(f.Data))
		return iox.ErrMore
	})
	return receipt, err
}

func (s *Sender) send(o interest.Offer, f Fragment) (urex.Receipt, error) {
	size := HeaderSize + len(f.Data)
	draft, err := s.output.Borrow(s.endpoint, size)
	if err != nil {
		return urex.Receipt{}, err
	}
	if _, err := f.Encode(draft.Bytes(0), draft.Bytes(1)); err != nil {
		_ = draft.Abort()
		return urex.Receipt{}, err
	}
	record, err := draft.Commit(size)
	if err != nil {
		_ = draft.Abort()
		return urex.Receipt{}, err
	}
	d := Disclosure{
		Endpoint: s.endpoint, Position: f.Position, Kind: f.Kind, Entity: o.Entity, Spatial: o.Spatial,
		Key: f.Key, Observation: f.Observation, Offset: f.Offset, Length: uint32(len(f.Data)), Total: f.Total,
		Identified: f.Kind == interest.Leave || f.Kind == interest.Update || f.Kind == interest.Enter && f.Offset != 0,
	}
	if decision := s.decide(d); decision != cove.Permit {
		_ = record.Return()
		if decision == cove.Reject {
			return urex.Receipt{}, interest.ErrDenied
		}
		return urex.Receipt{}, iox.ErrWouldBlock
	}
	receipt, err := s.output.TrySend(s.endpoint, record)
	if err != nil {
		_ = record.Return()
		if err == urex.ErrNotConnected {
			err = iox.ErrWouldBlock
		}
	}
	return receipt, err
}
