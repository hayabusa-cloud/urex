// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

// Code generated from a checked workflow graph; DO NOT EDIT.
//go:build linux

package workflow

import "io"
import "code.hybscloud.com/urex"

// Echo is an owner-only frame. Start from zero; do not copy or reset it
// before Step returns a terminal result. Poll the Runtime and visit each live
// frame once per bounded driver round. No other consumer may take its Inbox.
type Echo struct {
	pc       uint16
	stopping bool
	err      error
	message  urex.Message
	record   urex.Record
	receipt  urex.Receipt
}

// Step returns ErrMore after one live advance, ErrWouldBlock while pending,
// nil on normal termination, or an error after mandatory owned cleanup.
// Keep the same provider, policy and endpoint for the frame's entire lifetime.
func (w *Echo) Step(f *urex.Framed, p *urex.Policy[int], e urex.Endpoint) error {
	if w.pc == 256 {
		return w.err
	}
	if w.stopping {
		return w.retire()
	}
	if err := p.Check(e, urex.ResumeFrontier); err != nil {
		return w.stop(f, e, err)
	}
	switch w.pc {
	case 0:
		q, err := f.Inbox(e)
		if err != nil {
			return w.stop(f, e, err)
		}
		m, err := q.Take()
		if err == urex.ErrWouldBlock {
			return err
		}
		if err == io.EOF {
			w.pc = 5
			return urex.ErrMore
		}
		if err != nil {
			return w.stop(f, e, err)
		}
		w.message = m
		w.pc = 1
	case 1:
		if w.message.Len() <= 8192 {
			w.pc = 2
		} else {
			w.pc = 6
		}
	case 2:
		d, err := f.Borrow(e, w.message.Len())
		if err == urex.ErrWouldBlock {
			return err
		}
		if err != nil {
			return w.stop(f, e, err)
		}
		segment, offset := 0, 0
		for i := 0; i < w.message.Segments(); i++ {
			src := w.message.Bytes(i)
			for len(src) > 0 {
				dst := d.Bytes(segment)
				n := copy(dst[offset:], src)
				src = src[n:]
				offset += n
				if offset == len(dst) {
					segment++
					offset = 0
				}
			}
		}
		w.record, _ = d.Commit(w.message.Len())
		_ = w.message.Return()
		w.message = urex.Message{}
		w.pc = 3
	case 3:
		r, err := f.TrySend(e, w.record)
		if err == urex.ErrWouldBlock {
			return err
		}
		if err != nil {
			return w.stop(f, e, err)
		}
		w.receipt = r
		w.record = urex.Record{}
		w.pc = 4
	case 4:
		s, _ := w.receipt.Observe()
		if !s.Done || !s.Released {
			return urex.ErrWouldBlock
		}
		_ = w.receipt.Return()
		w.receipt = urex.Receipt{}
		w.pc = 0
		if s.Err != nil {
			return w.stop(f, e, s.Err)
		}
	case 5:
		if err := f.End(e, urex.Output); err != nil {
			return w.stop(f, e, err)
		}
		if err := f.End(e, urex.Input); err != nil {
			return w.stop(f, e, err)
		}
		w.pc = 256
		return nil
	case 6:
		return w.stop(f, e, urex.ErrClosed)
	}
	return urex.ErrMore
}
func (w *Echo) stop(f *urex.Framed, e urex.Endpoint, err error) error {
	w.err = err
	w.stopping = true
	_ = f.Abort(e)
	return w.retire()
}
func (w *Echo) retire() error {
	switch w.pc {
	case 1, 2, 6:
		_ = w.message.Return()
		w.message = urex.Message{}
	case 3:
		_ = w.record.Return()
		w.record = urex.Record{}
	case 4:
		if err := w.receipt.Return(); err == urex.ErrWouldBlock {
			return err
		}
		w.receipt = urex.Receipt{}
	}
	w.pc = 256
	return w.err
}
