// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package main

import (
	"errors"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

type acceptOp struct{ fd int32 }

var errAcceptCapacity = errors.New("runner: unclaimed accept capacity exhausted")

// acceptOwner retains acquired descriptors until take transfers ownership.
// Observing an fd in an event alone grants no authority to close or use it.
type acceptOwner struct {
	ring                                         *uring.Uring
	target, control                              *uring.ExtSQE
	id                                           takt.RouteID
	generation                                   uint64
	active, controlLive, cancelWanted, abandoned bool
	cqes                                         []uring.ExtCQE
	events                                       []takt.StreamCompletion[int32]
	fds                                          []int32
	closed                                       int
	fault                                        error
}

func newAcceptOwner(r *uring.Uring, n int) (*acceptOwner, error) {
	if n <= 0 {
		return nil, uring.ErrInvalidParam
	}
	target := r.ExtSQE()
	if target == nil {
		return nil, iox.ErrWouldBlock
	}
	control := r.ExtSQE()
	if control == nil {
		r.PutExtSQE(target)
		return nil, iox.ErrWouldBlock
	}
	o := &acceptOwner{ring: r, target: target, control: control, cqes: make([]uring.ExtCQE, n), events: make([]takt.StreamCompletion[int32], 0, n), fds: make([]int32, n)}
	for i := range o.fds {
		o.fds[i] = -1
	}
	return o, nil
}
func (o *acceptOwner) Subscribe(op kont.Operation) (takt.RouteID, error) {
	if o.fault != nil {
		return takt.RouteID{}, o.fault
	}
	if o.abandoned {
		return takt.RouteID{}, takt.ErrDisposed
	}
	if o.active || o.controlLive || len(o.events) != 0 {
		return takt.RouteID{}, iox.ErrWouldBlock
	}
	a, ok := op.(acceptOp)
	if !ok {
		return takt.RouteID{}, uring.ErrInvalidParam
	}
	ctx := uring.PackExtended(o.target).WithFD(iofd.FD(a.fd))
	if err := o.ring.SubmitAcceptMultishot(ctx); err != nil {
		return takt.RouteID{}, err
	}
	o.generation++
	o.id = takt.NewRouteID(takt.Token(uring.PackExtended(o.target).Raw()), o.generation)
	o.active = true
	o.cancelWanted = false
	return o.id, nil
}
func (o *acceptOwner) Cancel(id takt.RouteID) error {
	if id != o.id || !o.active {
		return takt.ErrUnknownSubscription
	}
	o.cancelWanted = true
	return o.cancel()
}
func (o *acceptOwner) cancel() error {
	if !o.cancelWanted || !o.active || o.controlLive {
		return nil
	}
	if err := o.ring.AsyncCancel(uring.PackExtended(o.control), uring.PackExtended(o.target).Raw()); err != nil {
		return err
	}
	o.controlLive = true
	return nil
}
func (o *acceptOwner) closeFD(fd int32) { _ = zcall.Close(uintptr(fd)); o.closed++ }
func (o *acceptOwner) keep(fd int32) bool {
	for i, v := range o.fds {
		if v < 0 {
			o.fds[i] = fd
			return true
		}
	}
	return false
}
func (o *acceptOwner) take(fd int32) bool {
	for i, v := range o.fds {
		if v == fd {
			o.fds[i] = -1
			return true
		}
	}
	return false
}
func (o *acceptOwner) service() error {
	cancelErr := o.cancel()
	n, err := o.ring.WaitExtended(o.cqes)
	if err != nil && !iox.IsWouldBlock(err) {
		o.fault = err
		return err
	}
	for _, c := range o.cqes[:n] {
		o.observe(c)
	}
	clear(o.cqes[:n])
	if cancelErr != nil && !iox.IsWouldBlock(cancelErr) {
		o.fault = cancelErr
		return cancelErr
	}
	return nil
}
func (o *acceptOwner) Poll(out []takt.StreamCompletion[int32]) (int, error) {
	if len(o.events) == 0 {
		if o.fault != nil {
			return 0, o.fault
		}
		if err := o.service(); err != nil {
			if len(o.events) == 0 {
				return 0, err
			}
		}
	}
	n := copy(out, o.events)
	copy(o.events, o.events[n:])
	clear(o.events[len(o.events)-n:])
	o.events = o.events[:len(o.events)-n]
	return n, nil
}
func (o *acceptOwner) stop() {
	o.abandoned = true
	o.cancelWanted = true
	clear(o.events)
	o.events = o.events[:0]
	for i, fd := range o.fds {
		if fd >= 0 {
			o.closeFD(fd)
			o.fds[i] = -1
		}
	}
}
func (o *acceptOwner) settled() bool {
	if o.active || o.controlLive || len(o.events) != 0 {
		return false
	}
	for _, fd := range o.fds {
		if fd >= 0 {
			return false
		}
	}
	return true
}
func (o *acceptOwner) release() error {
	if !o.abandoned || !o.settled() {
		return iox.ErrWouldBlock
	}
	if o.target != nil {
		o.ring.PutExtSQE(o.target)
		o.ring.PutExtSQE(o.control)
		o.target = nil
		o.control = nil
	}
	return nil
}

func (o *acceptOwner) observe(c uring.ExtCQE) {
	if c.Ext == o.control {
		o.controlLive = false
		return
	}
	more := c.HasMore()
	if !more {
		o.active = false
	}
	e := takt.StreamCompletion[int32]{ID: o.id, More: more, Value: c.Res, HasValue: c.Res >= 0}
	if c.Res < 0 {
		e.EventErr = zcall.Errno(-c.Res)
	}
	if e.HasValue {
		if o.abandoned {
			o.closeFD(c.Res)
		} else if !o.keep(c.Res) {
			o.closeFD(c.Res)
			e.HasValue = false
			e.EventErr = errAcceptCapacity
		}
	}
	if !o.abandoned {
		o.events = append(o.events, e)
	}
}
