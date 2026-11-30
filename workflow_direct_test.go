// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"io"

	"code.hybscloud.com/urex"
)

// Independent direct control for the same receive/length/build/send/receipt
// protocol. It shares the existing native I/O APIs, not a workflow interpreter
// or generated control helper. One call has the same single-node quantum.
type directEcho struct {
	phase   uint8
	closing bool
	cause   error
	input   urex.Message
	output  urex.Record
	ack     urex.Receipt
}

func (d *directEcho) step(f *urex.Framed, p *urex.Policy[int], e urex.Endpoint) error {
	if d.phase == 7 {
		return d.cause
	}
	if d.closing {
		return d.cleanup()
	}
	if err := p.Check(e, urex.ResumeFrontier); err != nil {
		return d.abort(f, e, err)
	}
	switch d.phase {
	case 0:
		in, err := f.Inbox(e)
		if err != nil {
			return d.abort(f, e, err)
		}
		message, err := in.Take()
		if err == urex.ErrWouldBlock {
			return err
		}
		if err == io.EOF {
			d.phase = 5
			return urex.ErrMore
		}
		if err != nil {
			return d.abort(f, e, err)
		}
		d.input = message
		d.phase = 1
	case 1:
		d.phase = 2
		if d.input.Len() > 8192 {
			d.phase = 6
		}
	case 2:
		draft, err := f.Borrow(e, d.input.Len())
		if err == urex.ErrWouldBlock {
			return err
		}
		if err != nil {
			return d.abort(f, e, err)
		}
		segment, offset := 0, 0
		for i := range d.input.Segments() {
			source := d.input.Bytes(i)
			for len(source) > 0 {
				destination := draft.Bytes(segment)
				count := copy(destination[offset:], source)
				offset += count
				source = source[count:]
				if offset == len(destination) {
					segment++
					offset = 0
				}
			}
		}
		d.output, _ = draft.Commit(d.input.Len())
		_ = d.input.Return()
		d.input = urex.Message{}
		d.phase = 3
	case 3:
		ack, err := f.TrySend(e, d.output)
		if err == urex.ErrWouldBlock {
			return err
		}
		if err != nil {
			return d.abort(f, e, err)
		}
		d.ack = ack
		d.output = urex.Record{}
		d.phase = 4
	case 4:
		result, _ := d.ack.Observe()
		if !result.Done || !result.Released {
			return urex.ErrWouldBlock
		}
		_ = d.ack.Return()
		d.ack = urex.Receipt{}
		d.phase = 0
		if result.Err != nil {
			return d.abort(f, e, result.Err)
		}
	case 5:
		if err := f.End(e, urex.Output); err != nil {
			return d.abort(f, e, err)
		}
		if err := f.End(e, urex.Input); err != nil {
			return d.abort(f, e, err)
		}
		d.phase = 7
		return nil
	case 6:
		return d.abort(f, e, urex.ErrClosed)
	}
	return urex.ErrMore
}

func (d *directEcho) abort(f *urex.Framed, e urex.Endpoint, err error) error {
	d.cause = err
	d.closing = true
	_ = f.Abort(e)
	return d.cleanup()
}
func (d *directEcho) cleanup() error {
	switch d.phase {
	case 1, 2, 6:
		_ = d.input.Return()
		d.input = urex.Message{}
	case 3:
		_ = d.output.Return()
		d.output = urex.Record{}
	case 4:
		if err := d.ack.Return(); err == urex.ErrWouldBlock {
			return err
		}
		d.ack = urex.Receipt{}
	}
	d.phase = 7
	return d.cause
}
