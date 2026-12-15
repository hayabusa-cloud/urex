// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func TestServeMuxCopySubscribers(t *testing.T) {
	var base urex.ServeMux
	for range 3 {
		base.OnListen(func(context.Context, urex.Listener) {})
	}
	var copies [8]urex.ServeMux
	var calls [8]int
	var writers sync.WaitGroup
	for i := range copies {
		copies[i] = base
		writers.Go(func() {
			copies[i].OnListen(func(context.Context, urex.Listener) { calls[i]++ })
		})
	}
	writers.Wait()
	for i := range copies {
		copies[i].HandleListen(t.Context(), 1)
		if calls[i] != 1 {
			t.Fatalf("copy %d delivered %d calls to its subscriber", i, calls[i])
		}
	}
}

func TestServeMuxCopyOwnership(t *testing.T) {
	for _, phase := range []string{"unbound", "bound", "children"} {
		t.Run(phase, func(t *testing.T) {
			var a urex.ServeMux
			for range 3 {
				if phase == "children" {
					a.HandleAny(&acceptOnly{fn: func() {}})
				} else {
					a.OnListen(func(context.Context, urex.Listener) {})
				}
			}
			b := a
			left, right := new(urex.ServeMux), new(urex.ServeMux)
			var calls string
			left.OnListen(func(context.Context, urex.Listener) { calls += "a" })
			right.OnListen(func(context.Context, urex.Listener) { calls += "b" })
			add := func() {
				a.Handle(left)
				b.Handle(right)
			}
			if phase != "bound" {
				add()
			}
			ra := newLifetimeRuntime(t, &a)
			if phase == "children" {
				l, r := new(publicRuntimeBinder), new(publicRuntimeBinder)
				left.Handle(l)
				right.Handle(r)
				if l.rt != ra || r.rt != nil {
					t.Fatalf("child owners = %p, %p, want %p, nil", l.rt, r.rt, ra)
				}
			}
			rb := newLifetimeRuntime(t, &b)
			if phase == "bound" {
				add()
			}
			rejectForeignHandler(t, &a, right)
			rejectForeignHandler(t, &b, left)
			for _, r := range []*urex.Runtime{ra, rb} {
				if err := r.Listen("tcp4", "127.0.0.1:0"); err != nil {
					t.Fatal(err)
				}
			}
			if calls != "ab" {
				t.Fatalf("listener trace = %q, want ab", calls)
			}
		})
	}
}

type dispatcherValue struct{ urex.CodeDispatcher }

func (dispatcherValue) HandleData(context.Context, urex.Conn, []byte) {}

// The value forwards events, but only the pointer exposes the receiver.
type listenerRoute struct{ urex.Handler }

func (r *listenerRoute) RuntimeChildren() []any { return []any{r.Handler} }

type listenerGroup []any

func (g *listenerGroup) RuntimeChildren() []any { return *g }
func (g listenerGroup) HandleListen(ctx context.Context, l urex.Listener) {
	for _, child := range g {
		child.(urex.ListenHandler).HandleListen(ctx, l)
	}
}

func TestServeMuxLostBinding(t *testing.T) {
	fallback := new(urex.ServeMux)
	newLifetimeRuntime(t, fallback)
	tree := new(urex.HandlerTree)
	tree.Build()
	d := urex.NewCodeDispatcher(tree, fallback, func([]byte) urex.EventCode { return 0 })
	bound := new(urex.ServeMux)
	r := newLifetimeRuntime(t, bound)
	var calls int
	fallback.OnListen(func(context.Context, urex.Listener) { calls++ })
	route := listenerRoute{fallback}
	group := listenerGroup{fallback}
	for _, v := range []any{
		*d, dispatcherValue{*d},
		urex.EchoHandler{}, urex.ForwardHandler{}, urex.EffHandler{}, urex.SessionHandler{},
		*urex.NewEchoHandler(nil),
		route, group, publicRuntimeBinder{}, legacyRuntimeBinder{}, countedConnFinalizer{},
	} {
		m := new(urex.ServeMux)
		m.HandleAny(v)
		opts := urex.RuntimeOptions{Options: []uring.OptionFunc{bindingTestRing, func(*uring.Options) {
			t.Errorf("%T reached ring setup", v)
		}}}
		got, err := urex.NewRuntime(m, opts)
		if got != nil {
			got.Stop()
		}
		if got != nil || !errors.Is(err, urex.ErrInvalidHandlerGraph) {
			t.Errorf("%T: runtime=%p err=%v", v, got, err)
		}
		rejectInvalidRegistration(t, bound, v)
	}
	rejectForeignHandler(t, bound, d)
	rejectForeignHandler(t, bound, &route)
	rejectForeignHandler(t, bound, &publicRuntimeContainer{child: &group})
	if err := r.Listen("tcp4", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("rejected registrations delivered %d listener callbacks", calls)
	}
}

func rejectInvalidRegistration(t *testing.T, mux *urex.ServeMux, v any) {
	t.Helper()
	defer func() {
		if p := recover(); p != urex.ErrInvalidHandlerGraph {
			t.Errorf("%T: panic = %v, want ErrInvalidHandlerGraph", v, p)
		}
	}()
	mux.HandleAny(v)
}

func TestLateRegistrationFirstError(t *testing.T) {
	var left, right urex.ServeMux
	owner := newLifetimeRuntime(t, &left)
	newLifetimeRuntime(t, &right)
	child := new(publicRuntimeBinder)
	driver, err := urex.NewDriver(urex.DriverOptions{
		Step: func(time.Time, bool) urex.DriverState { return urex.DriverState{Retired: true} },
	})
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	childFirst := &bindingTrace{events: &events, children: []any{child, driver}}
	driverFirst := &bindingTrace{events: &events, children: []any{driver, child}}

	// The driver is absent from both schedules. Neither order can succeed.
	rejectInvalidRegistration(t, &right, childFirst)
	rejectInvalidRegistration(t, &right, driverFirst)
	left.Handle(child)
	rejectForeignHandler(t, &right, childFirst)
	rejectInvalidRegistration(t, &right, driverFirst)
	if child.rt != owner || childFirst.rt != nil || driverFirst.rt != nil {
		t.Fatal("a rejected extension changed ownership")
	}
}

func TestServiceReceiverIdentity(t *testing.T) {
	steps := 0
	d, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
		steps++
		return urex.DriverState{Retired: stopping}
	}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := urex.NewDatagrams(urex.DatagramOptions{
		Receives: 1, Records: 1, Attempts: true, OnWritable: func(urex.PacketWait, error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A copy has its own free-list head but shares the original packet slots.
	d0, p0 := *d, *p
	for _, mw := range []urex.Middleware{d0.Middleware(), p0.Middleware()} {
		opts := urex.RuntimeOptions{Options: []uring.OptionFunc{bindingTestRing, func(*uring.Options) {
			t.Error("copied service reached ring setup")
		}}}
		r, err := urex.NewRuntime(urex.Apply(urex.NoopHandler{}, d.Middleware(), p.Middleware(), mw), opts)
		if r != nil {
			r.Stop()
		}
		if r != nil || err != urex.ErrInvalidHandlerGraph {
			t.Fatalf("copied service: runtime=%p err=%v", r, err)
		}
	}
	m := new(urex.ServeMux)
	r := driverRuntime(t, urex.Apply(m, d.Middleware(), p.Middleware()))
	d1, p1 := *d, *p
	for _, v := range []any{d1, p1, struct{ urex.Driver }{d1}, struct{ urex.Datagrams }{p1}} {
		rejectInvalidRegistration(t, m, v)
	}
	m.HandleAny(struct {
		*urex.Driver
		*urex.Datagrams
	}{d, p})
	rejectInvalidRegistration(t, m, d1.Middleware()(urex.NoopHandler{}))
	rejectInvalidRegistration(t, m, p1.Middleware()(urex.NoopHandler{}))
	if err := p1.BindFD(-1); err != urex.ErrClosed {
		t.Fatalf("copy attempted descriptor setup: %v", err)
	}
	bindUDP4Host(t, p)
	live := *p
	draft, err := p.Borrow(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Borrow(1); err != urex.ErrClosed {
		t.Errorf("copied pool borrow: %v", err)
	}
	if _, err := live.WaitWritable(urex.PacketWaitStorage); err != urex.ErrClosed {
		t.Errorf("copied host wait: %v", err)
	}
	if err := draft.Abort(); err != nil {
		t.Fatal(err)
	}
	if err := r.Poll(); err != nil || steps != 1 {
		t.Fatalf("first poll: steps=%d err=%v", steps, err)
	}
	if d1.Wake() != urex.ErrClosed || d.Wake() != nil {
		t.Fatal("wake must target the scheduled driver")
	}
	if err := r.Poll(); err != nil || steps != 2 {
		t.Fatalf("second poll: steps=%d err=%v", steps, err)
	}
}
