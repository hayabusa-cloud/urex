// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package main

import (
	"code.hybscloud.com/iofd"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

type operation struct {
	kind   uint8
	fd     int32
	buffer []byte
}

func (operation) OpResult() int32 { return 0 }

type result struct {
	token takt.Token
	value int32
}
type nativeRecord struct {
	ext                            *uring.ExtSQE
	buffer                         []byte
	token                          takt.Token
	used, terminal, control, reply bool
	value                          int32
}

// owner exclusively drives a ring. The caller retains descriptor authority.
// Contexts stay reserved until release, even when ordinary capacity is idle.
type owner struct {
	ring          *uring.Uring
	records       []nativeRecord
	control       *uring.ExtSQE
	controlTarget int
	cqes          []uring.ExtCQE
	ready         []int
	next          takt.Token
	stopping      bool
	cursor        int
	fault         error
}

func newOwner(ring *uring.Uring, capacity int) (*owner, error) {
	if capacity <= 0 {
		return nil, uring.ErrInvalidParam
	}
	o := &owner{ring: ring, records: make([]nativeRecord, capacity),
		cqes: make([]uring.ExtCQE, capacity+1), ready: make([]int, 0, capacity), controlTarget: -1}
	for i := range o.records {
		ext := ring.ExtSQE()
		if ext == nil {
			for j := range i {
				ring.PutExtSQE(o.records[j].ext)
			}
			return nil, iox.ErrWouldBlock
		}
		o.records[i].ext = ext
		*uring.CastUserData[int](ext) = i
	}
	o.control = ring.ExtSQE()
	if o.control == nil {
		for i := range o.records {
			ring.PutExtSQE(o.records[i].ext)
		}
		return nil, iox.ErrWouldBlock
	}
	return o, nil
}

func (o *owner) submit(op operation) (takt.Token, error) {
	if o.fault != nil {
		return 0, o.fault
	}
	if o.stopping {
		return 0, takt.ErrDisposed
	}
	if op.kind > 2 || (op.kind == 1 && op.buffer == nil) {
		return 0, uring.ErrInvalidParam
	}
	for i := range o.records {
		r := &o.records[i]
		if r.used {
			continue
		}
		r.buffer = op.buffer // GC-visible root established before publication.
		ctx := uring.PackExtended(r.ext)
		var err error
		switch op.kind {
		case 0:
			err = o.ring.Nop(ctx)
		case 1:
			err = o.ring.ReceiveFD(ctx, iofd.FD(op.fd), op.buffer)
		case 2:
			err = o.ring.SendFD(ctx, iofd.FD(op.fd), op.buffer)
		}
		if err != nil {
			r.buffer = nil
			return 0, err
		}
		o.next++
		r.token = o.next
		r.used = true
		return r.token, nil
	}
	return 0, iox.ErrWouldBlock
}

func (o *owner) retire(i int) {
	r := &o.records[i]
	if r.terminal && !r.control && !r.reply {
		ext := r.ext
		*r = nativeRecord{ext: ext}
	}
}

// observe accounts a CQE without returning a context prematurely. Target and
// control may arrive in either order; the old target identity remains pinned.
func (o *owner) observe(c uring.ExtCQE) {
	if c.Ext == o.control {
		i := o.controlTarget
		o.controlTarget = -1
		o.records[i].control = false
		o.retire(i)
		return
	}
	i := *uring.CastUserData[int](c.Ext)
	r := &o.records[i]
	r.terminal = true
	r.value = c.Res
	r.reply = !o.stopping
	if r.reply {
		o.ready = append(o.ready, i)
	}
	o.retire(i)
}

func (o *owner) cancelOne() error {
	if !o.stopping || o.controlTarget != -1 {
		return nil
	}
	for range len(o.records) {
		i := o.cursor
		o.cursor = (o.cursor + 1) % len(o.records)
		r := &o.records[i]
		if !r.used || r.terminal {
			continue
		}
		if err := o.ring.AsyncCancel(uring.PackExtended(o.control), uring.PackExtended(r.ext).Raw()); err != nil {
			return err
		}
		r.control = true
		o.controlTarget = i
		break
	}
	return nil
}

func (o *owner) service() (bool, error) {
	cancelErr := o.cancelOne()
	// Even refused cancellation needs provider service to recover SQ capacity.
	n, err := o.ring.WaitExtended(o.cqes)
	if err != nil && !iox.IsWouldBlock(err) {
		o.fault = err
		return false, err
	}
	for _, c := range o.cqes[:n] {
		o.observe(c)
	}
	clear(o.cqes[:n])
	if cancelErr != nil && !iox.IsWouldBlock(cancelErr) {
		o.fault = cancelErr
		return n > 0, cancelErr
	}
	return n > 0, nil
}

func (o *owner) poll(out []result) (int, error) {
	if len(o.ready) == 0 {
		if o.fault != nil {
			return 0, o.fault
		}
		if _, err := o.service(); err != nil {
			if len(o.ready) == 0 {
				return 0, err
			}
		}
	}
	n := min(len(out), len(o.ready))
	for j, i := range o.ready[:n] {
		r := &o.records[i]
		out[j] = result{r.token, r.value}
		r.reply = false
		o.retire(i)
	}
	copy(o.ready, o.ready[n:])
	o.ready = o.ready[:len(o.ready)-n]
	return n, nil
}

func (o *owner) stop() {
	o.stopping = true
	o.ready = o.ready[:0]
	for i := range o.records {
		o.records[i].reply = false
		o.retire(i)
	}
}
func (o *owner) settled() bool {
	if o.controlTarget != -1 || len(o.ready) != 0 {
		return false
	}
	for i := range o.records {
		if o.records[i].used {
			return false
		}
	}
	return true
}
func (o *owner) release() error {
	if !o.stopping || !o.settled() {
		return iox.ErrWouldBlock
	}
	if o.control != nil {
		for i := range o.records {
			o.ring.PutExtSQE(o.records[i].ext)
			o.records[i].ext = nil
		}
		o.ring.PutExtSQE(o.control)
		o.control = nil
	}
	return nil
}

type adapter struct {
	owner   *owner
	results []result
}

func newAdapter(o *owner) *adapter { return &adapter{o, make([]result, len(o.records))} }
func (a *adapter) Submit(op kont.Operation) (takt.Token, error) {
	x, ok := op.(operation)
	if !ok {
		return 0, uring.ErrInvalidParam
	}
	return a.owner.submit(x)
}

type scalarDecoder struct{}

func (scalarDecoder) DecodeCompletion(x, y uint64) kont.Resumed { return int32(x) }
func (a *adapter) Poll(out []takt.Completion) (int, error) {
	n, err := a.owner.poll(a.results[:min(len(out), len(a.results))])
	for i, r := range a.results[:n] {
		// Negative scalar results are operation replies, not service failures.
		out[i] = takt.NewInlineCompletion(r.token, uint64(uint32(r.value)), 0, scalarDecoder{}, nil)
	}
	return n, err
}
