// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "time"

// ByteStreamOptions provisions bounded, unframed stream storage. Zero counts
// select the same defaults as FramedOptions. MaxRecord bounds an output record,
// not a wire message. OnData receives arbitrary transport fragments.
type ByteStreamOptions struct {
	Residents, Blocks, Records, InputBlocks, MaxRecord int
	// OnOpen runs once after successful transport setup and the existing
	// accept/connect Handler callback, before input. Closed, expired or stopped
	// admissions do not open. Admission contains the actual connection identity.
	// Initialize provisioned binding state and wake a Driver here; do not
	// reenter Runtime/Policy, invoke application callbacks or send output.
	// Guarded protocol startup belongs in Driver.Step. Receive-arm retries
	// do not reopen; a terminal arm failure follows ordinary finalization.
	OnOpen    func(Endpoint, Admission)
	OnData    func(Endpoint, StreamChunk)
	OnReceipt func(Receipt)
	OnEnd     func(Endpoint, Direction)
}

// ByteStream binds unframed bytes to one Runtime. It shares the native record,
// receipt and input-loan ownership contracts with Framed, but adds no prefix
// and infers no message boundaries. All calls run on the runtime owner.
type ByteStream struct {
	storage *Framed
	onOpen  func(Endpoint, Admission)
	onData  func(Endpoint, StreamChunk)
}

// NewByteStream provisions storage before activation. Bind it with
// RuntimeOptions.Stream and a Policy with matching resident capacity.
func NewByteStream(o ByteStreamOptions) (*ByteStream, error) {
	f, err := NewFramed(FramedOptions{
		Residents: o.Residents, Blocks: o.Blocks, Records: o.Records,
		InputBlocks: o.InputBlocks, MaxMessage: o.MaxRecord,
		OnReceipt: o.OnReceipt, OnEnd: o.OnEnd,
	})
	if err != nil {
		return nil, err
	}
	s := &ByteStream{storage: f, onOpen: o.OnOpen, onData: o.OnData}
	f.stream = s
	return s, nil
}

// Borrow reserves an output draft and returns ErrClosed once shutdown is requested.
// Commit seals the chosen prefix. An empty record completes in FIFO order
// without submitting a socket send.
func (s *ByteStream) Borrow(e Endpoint, size int) (Draft, error) {
	return s.storage.Borrow(e, size)
}

// TrySend atomically transfers a sealed record from this provider. Rejection
// leaves ownership with the caller. Completion describes local transport only.
func (s *ByteStream) TrySend(e Endpoint, r Record) (Receipt, error) {
	return s.storage.TrySend(e, r)
}

// End closes one direction using the native half-close contract. Output drains
// accepted records before shutdown; input preserves retained loans.
func (s *ByteStream) End(e Endpoint, d Direction) error { return s.storage.End(e, d) }

// Abort stops the endpoint while preserving outstanding host and caller loans.
func (s *ByteStream) Abort(e Endpoint) error { return s.storage.Abort(e) }

// StreamChunk is a callback-scoped borrowed byte view. Process it before the
// callback returns, or Retain it to hold its backing block explicitly.
type StreamChunk struct{ chunk InputChunk }

// Bytes returns the received bytes, with capacity clipped to length.
func (c StreamChunk) Bytes() []byte { return c.chunk.Data }

// Retain holds the backing block until InputLoan.Return. The endpoint's waiter
// budget bounds retained loans; failure does not retain anything.
func (c StreamChunk) Retain() (InputLoan, error) { return c.chunk.Retain() }

func (r *Runtime) activateStream(conn Conn) error {
	s := r.opts.Stream
	if s == nil || s.onOpen == nil {
		return nil
	}
	if err := r.checkRecv(conn); err != nil {
		return err
	}
	e := r.sends[conn].endpoint
	s.onOpen(e, e.owner.slots[e.slot].admission)
	return nil
}

func (s *ByteStream) deliver(c *framedConn) bool {
	f, e := s.storage, c.endpoint
	if err := f.runtime.opts.Policy.check(e, DeliveryFrontier, time.Now()); err != nil {
		e.owner.abort(e, err)
		return true
	}
	b := &c.inputs[c.active]
	chunk := InputChunk{owner: f, endpoint: e, block: c.active, generation: b.generation}
	chunk.Data = b.bytes(c.cursor, c.length)
	c.cursor = c.length
	if s.onData != nil {
		s.onData(e, StreamChunk{chunk: chunk})
	}
	return true
}
