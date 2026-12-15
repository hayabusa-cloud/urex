// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "time"

// DriverState describes the residual work after one bounded protocol step.
// Ready requests another round; Deadline schedules an absolute local wake.
// Retired asserts that the driver has discharged all of its obligations and
// needs no more calls. It does not release any outstanding transport loan.
type DriverState struct {
	Ready    bool
	Deadline time.Time
	Retired  bool
}

// DriverOptions binds protocol service callbacks before runtime activation.
// Step must do bounded, nonblocking work. Its stopping argument is true during
// shutdown, when only cleanup and retirement may proceed. Stop is an optional
// one-time notification before the first stopping step.
type DriverOptions struct {
	Step func(now time.Time, stopping bool) DriverState
	Stop func()
}

// Driver services protocol state on the Runtime owner, independently of
// optional Handler event delivery. Mount its Middleware before NewRuntime.
// Keep the pointer returned by [NewDriver]. Do not copy a Driver.
// A driver belongs to one runtime for its lifetime. All calls, including Wake,
// must be serialized on that owner; this is not a cross-goroutine wake queue.
type Driver struct {
	options  DriverOptions
	self     *Driver
	runtime  *Runtime
	deadline time.Time
	ready    bool
	retired  bool
}

// NewDriver creates a driver ready for its first step. Step must be non-nil.
func NewDriver(o DriverOptions) (*Driver, error) {
	if o.Step == nil {
		return nil, ErrInvalidParam
	}
	d := &Driver{options: o, ready: true}
	d.self = d
	return d, nil
}

// Middleware registers bounded service without changing Handler event order.
// Multiple paths to the same driver share one step per eligible round.
// Protocol guards must authorize the work performed by Step itself; mounting
// a driver does not authorize bypassing application policy.
func (d *Driver) Middleware() Middleware {
	return func(next Handler) Handler { return newServiceHandler(next, d) }
}

// Wake requests service in the next eligible round. Repeated wakes coalesce;
// a wake issued inside Step survives that step's returned Ready value.
func (d *Driver) Wake() error {
	if d.self != d || d.retired {
		return ErrClosed
	}
	d.ready = true
	return nil
}

func (d *Driver) runtimeDriver() *Driver { return d }

func (d *Driver) register(r *Runtime) {
	if d.runtime != nil {
		return
	}
	d.runtime = r
	r.drivers = append(r.drivers, d)
}

type serviceHandler struct {
	delegatingHandler
	children [2]any
}

func newServiceHandler(next Handler, service any) *serviceHandler {
	return &serviceHandler{delegatingHandler: delegatingHandler{next: next}, children: [2]any{next, service}}
}

func (h *serviceHandler) runtimeChildren() []any { return h.children[:] }

func (r *Runtime) stopDrivers() {
	for _, d := range r.drivers {
		d.ready = true
		if d.options.Stop != nil {
			d.options.Stop()
		}
	}
}

func (r *Runtime) stepDrivers(now time.Time) bool {
	progress := false
	retired := 0
	for i, d := range r.drivers {
		if !r.stopRequested && (d.ready || !d.deadline.IsZero() && !now.Before(d.deadline)) {
			d.ready = false
			next := d.options.Step(now, r.stopped)
			progress = true
			if next.Retired {
				d.deadline = time.Time{}
				d.retired = true
				retired++
				continue
			}
			d.ready = d.ready || next.Ready
			d.deadline = next.Deadline
		}
		// Keep the live prefix in order. Swapping leaves each driver
		// visible exactly once to snapshots taken by later callbacks.
		if retired != 0 {
			j := i - retired
			r.drivers[j], r.drivers[i] = d, r.drivers[j]
		}
	}
	if retired != 0 {
		n := len(r.drivers) - retired
		clear(r.drivers[n:])
		r.drivers = r.drivers[:n]
	}
	return progress
}

func (r *Runtime) driverDeadline(deadline time.Time) time.Time {
	for _, d := range r.drivers {
		if !d.deadline.IsZero() && (deadline.IsZero() || d.deadline.Before(deadline)) {
			deadline = d.deadline
		}
	}
	return deadline
}
