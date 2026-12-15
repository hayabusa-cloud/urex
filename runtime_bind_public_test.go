// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

type publicRuntimeBinder struct {
	urex.NoopHandler
	rt *urex.Runtime
}

func TestPublicRuntimeChildrenProviderRejectsNilChild(t *testing.T) {
	root := &publicRuntimeContainer{child: nil}
	rt, err := urex.NewRuntime(root, urex.DefaultRuntimeOptions())
	if rt != nil {
		rt.Stop()
		t.Fatal("NewRuntime returned a runtime for a nil child")
	}
	if !errors.Is(err, urex.ErrInvalidHandlerGraph) {
		t.Fatalf("NewRuntime err = %v, want %v", err, urex.ErrInvalidHandlerGraph)
	}
}

func (h *publicRuntimeBinder) BindRuntime(rt *urex.Runtime) { h.rt = rt }
func (h *publicRuntimeBinder) BoundRuntime() *urex.Runtime  { return h.rt }

type publicRuntimeContainer struct {
	urex.NoopHandler
	child any
}

func (h *publicRuntimeContainer) RuntimeChildren() []any { return []any{h.child} }

type bindingTrace struct {
	publicRuntimeBinder
	name     string
	events   *[]string
	children []any
}

func (h *bindingTrace) RuntimeChildren() []any {
	*h.events = append(*h.events, "inspect "+h.name)
	return h.children
}

func (h *bindingTrace) BindRuntime(rt *urex.Runtime) {
	*h.events = append(*h.events, "bind "+h.name)
	h.rt = rt
}

func TestRuntimeBindsInspectedGraph(t *testing.T) {
	var events []string
	first := &bindingTrace{name: "first", events: &events}
	second := &bindingTrace{name: "second", events: &events, children: []any{first}}
	mux := new(urex.ServeMux)
	mux.Handle(first)
	opts := urex.RuntimeOptions{Options: []uring.OptionFunc{bindingTestRing, func(*uring.Options) {
		events = append(events, "option")
		mux.Handle(second)
	}}}
	rt, err := urex.NewRuntime(mux, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Stop()
	want := []string{"inspect first", "option", "inspect first", "inspect second", "bind first", "bind second"}
	if !slices.Equal(events, want) || first.rt != rt || second.rt != rt {
		t.Fatalf("construction events %v, owners %p and %p, want %v and %p", events, first.rt, second.rt, want, rt)
	}

	events = nil
	fresh := &bindingTrace{name: "fresh", events: &events}
	late := &bindingTrace{name: "late", events: &events, children: []any{second, fresh, first, fresh}}
	fresh.children = []any{late}
	mux.Handle(late)
	want = []string{"inspect late", "inspect fresh", "bind late", "bind fresh"}
	if !slices.Equal(events, want) || late.rt != rt || fresh.rt != rt {
		t.Fatalf("registration events %v, owners %p and %p, want %v and %p", events, late.rt, fresh.rt, want, rt)
	}

	events = nil
	clone := mux.Clone()
	clone.Handle(fresh)
	bad := &bindingTrace{name: "bad", events: &events, children: []any{late, nil}}
	rejectInvalidRegistration(t, clone, bad)
	if !slices.Equal(events, []string{"inspect bad"}) || bad.rt != nil {
		t.Fatalf("rejected registration events %v, owner %p", events, bad.rt)
	}
}

type interruptedBinder struct{ publicRuntimeBinder }

func (h *interruptedBinder) BindRuntime(rt *urex.Runtime) {
	if h.rt == nil {
		h.rt = rt
		panic(h)
	}
}

func TestLateBindingPanic(t *testing.T) {
	mux := new(urex.ServeMux)
	rt := newLifetimeRuntime(t, mux)
	before := &countedConnFinalizer{calls: make(map[urex.Conn]int)}
	stop := new(interruptedBinder)
	after := new(publicRuntimeBinder)
	var events []string
	root := &bindingTrace{name: "root", events: &events, children: []any{before, stop, after}}
	func() {
		defer func() {
			if got := recover(); got != stop {
				t.Fatalf("panic = %v, want %p", got, stop)
			}
		}()
		mux.Handle(root)
	}()
	closeConn := func() urex.Conn {
		t.Helper()
		peer := lifetimePeer(t)
		conn, err := rt.Connect("tcp4", peer.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if err := rt.Close(conn); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	closeConn()
	if len(before.calls) != 0 || after.rt != nil {
		t.Errorf("interrupted binding installed finalizers %v or owner %p", before.calls, after.rt)
	}
	mux.Handle(root)
	conn := closeConn()
	if before.calls[conn] != 1 || after.rt != rt {
		t.Fatalf("retry finalizers %v, last owner %p, want one call and %p", before.calls, after.rt, rt)
	}
}

// The two embedded handlers leave only the explicit data callback visible.
// The subscriber still inherits the mux's child traversal by value.
type muxSubscriber struct {
	*urex.ServeMux
	urex.NoopHandler
	calls *int
	rt    *urex.Runtime
	binds int
}

func (s muxSubscriber) HandleData(context.Context, urex.Conn, []byte) { (*s.calls)++ }
func (s *muxSubscriber) BoundRuntime() *urex.Runtime                  { return s.rt }
func (s *muxSubscriber) BindRuntime(rt *urex.Runtime) {
	s.rt = rt
	s.binds++
}

func TestNewRuntimeRejectsPromotedValueContainer(t *testing.T) {
	mux := new(urex.ServeMux)
	calls := 0
	s := muxSubscriber{ServeMux: mux, calls: &calls}
	fresh := new(publicRuntimeBinder)
	check := func(root *urex.ServeMux) {
		t.Helper()
		opts := urex.RuntimeOptions{Options: []uring.OptionFunc{func(*uring.Options) {
			t.Fatal("ring option ran for an invalid graph")
		}}}
		rt, err := urex.NewRuntime(urex.CombineHandlers(fresh, root), opts)
		if rt != nil || !errors.Is(err, urex.ErrInvalidHandlerGraph) || fresh.rt != nil {
			t.Fatalf("runtime=%p err=%v owner=%p", rt, err, fresh.rt)
		}
	}

	// Check the empty provider before introducing a cycle in its child list.
	outer := new(urex.ServeMux)
	outer.HandleAny(s)
	check(outer)
	mux.HandleAny(s)
	mux.HandleData(t.Context(), 1, nil)
	if calls != 1 {
		t.Fatalf("standalone calls = %d, want 1", calls)
	}
	check(mux)
}

func TestServeMuxPromotedChildRegistration(t *testing.T) {
	mux := new(urex.ServeMux)
	rt := newLifetimeRuntime(t, mux)
	calls := 0
	s := muxSubscriber{ServeMux: mux, calls: &calls}
	func() {
		defer func() {
			if got := recover(); got != urex.ErrInvalidHandlerGraph {
				t.Fatalf("first registration panic = %v, want ErrInvalidHandlerGraph", got)
			}
		}()
		mux.HandleAny(s)
	}()

	mux.HandleAny(&s)
	mux.HandleAny(&s)
	if s.rt != rt || s.binds != 1 {
		t.Fatalf("owner=%p binds=%d, want %p and 1", s.rt, s.binds, rt)
	}
	client := lifetimeClient(t, rt)
	if _, err := client.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	pollLifetimeUntil(t, rt, func() bool { return calls > 0 })
	if calls != 2 {
		t.Fatalf("data calls = %d, want 2 for the two pointer registrations", calls)
	}
}

func TestPromotedContainerOwnership(t *testing.T) {
	// Both embedded handlers need their own binding. The wrapper exposes
	// the container's children without declaring any methods itself.
	type withMux struct {
		*urex.ServeMux
		*urex.EchoHandler
	}
	type withDispatcher struct {
		*urex.CodeDispatcher
		*urex.EchoHandler
	}
	root := new(urex.ServeMux)
	owner := newLifetimeRuntime(t, root)
	foreign := new(urex.ServeMux)
	newLifetimeRuntime(t, foreign)
	mux := new(urex.ServeMux)
	tree := new(urex.HandlerTree)
	tree.Build()
	dispatcher := urex.NewCodeDispatcher(tree, urex.NoopHandler{}, func([]byte) urex.EventCode { return 0 })
	a := &withMux{mux, urex.NewEchoHandler(nil)}
	b := &withDispatcher{dispatcher, urex.NewEchoHandler(nil)}
	root.HandleAny(a)
	root.HandleAny(b)

	// Neither container has a runtime-aware child to witness its owner.
	opts := urex.RuntimeOptions{Options: []uring.OptionFunc{func(*uring.Options) {
		t.Fatal("ring option ran for a foreign owner")
	}}}
	for _, child := range []any{
		a.EchoHandler, mux, &withMux{mux, urex.NewEchoHandler(nil)},
		b.EchoHandler, dispatcher, &withDispatcher{dispatcher, urex.NewEchoHandler(nil)},
	} {
		fresh := new(publicRuntimeBinder)
		graph := urex.CombineHandlers(fresh, &publicRuntimeContainer{child: child})
		rejectForeignHandler(t, foreign, graph)
		rt, err := urex.NewRuntime(graph, opts)
		if rt != nil || !errors.Is(err, urex.ErrHandlerBound) || fresh.rt != nil {
			t.Fatalf("%T: runtime=%p err=%v fresh owner=%p", child, rt, err, fresh.rt)
		}
	}
	late := new(publicRuntimeBinder)
	mux.Handle(late)
	if late.rt != owner {
		t.Fatalf("late owner=%p, want %p", late.rt, owner)
	}
}

func TestInvalidBuiltinReceiver(t *testing.T) {
	type echo struct{ *urex.EchoHandler }
	type mux struct{ *urex.ServeMux }
	type driver struct{ *urex.Driver }
	type packets struct{ *urex.Datagrams }
	for _, h := range []any{
		&struct{ *echo }{},
		&struct{ *mux }{},
		&struct{ *driver }{},
		&struct{ *packets }{},
		&struct{ *urex.ServeMux }{},
		&struct{ *urex.CodeDispatcher }{},
		&struct {
			*urex.ServeMux
			*urex.EchoHandler
		}{ServeMux: new(urex.ServeMux)},
		&struct{ *urex.ForwardHandler }{},
		&struct{ *urex.EffHandler }{},
		&struct{ *urex.SessionHandler }{},
		// The receiver exists, but its runtime reference does not.
		new(urex.EchoHandler),
		new(urex.ForwardHandler),
		new(urex.EffHandler),
		new(urex.SessionHandler),
	} {
		opts := urex.RuntimeOptions{Options: []uring.OptionFunc{func(*uring.Options) {
			t.Fatalf("%T: ring option ran for an invalid receiver", h)
		}}}
		rt, err := urex.NewRuntime(&publicRuntimeContainer{child: h}, opts)
		if rt != nil {
			rt.Stop()
		}
		if rt != nil || !errors.Is(err, urex.ErrInvalidHandlerGraph) {
			t.Errorf("%T: runtime=%p err=%v", h, rt, err)
		}
	}
}

func TestNilIntermediateReceiver(t *testing.T) {
	type extra struct{ *urex.EchoHandler }
	type wrapper struct {
		*urex.ServeMux
		*extra
	}
	// The mux supplies the callbacks. The promoted owner query must cross
	// the nil extra pointer before it can reach the echo handler.
	h := &wrapper{ServeMux: new(urex.ServeMux)}
	calls := 0
	h.OnDisconnect(func(context.Context, urex.Conn) { calls++ })
	root := new(urex.ServeMux)
	opts := urex.RuntimeOptions{Options: []uring.OptionFunc{bindingTestRing, func(*uring.Options) {
		root.Handle(h)
	}}}
	rt, err := urex.NewRuntime(root, opts)
	if rt != nil {
		rt.Stop()
		t.Fatal("accepted a missing receiver during setup")
	}
	if !errors.Is(err, urex.ErrInvalidHandlerGraph) {
		t.Fatalf("NewRuntime error = %v", err)
	}

	bound := new(urex.ServeMux)
	newLifetimeRuntime(t, bound)
	reject := func() {
		t.Helper()
		defer func() {
			if got := recover(); got != urex.ErrInvalidHandlerGraph {
				t.Fatalf("late registration panic = %v", got)
			}
		}()
		bound.Handle(h)
	}
	reject()
	h.extra = &extra{new(urex.EchoHandler)}
	reject()
	h.extra = &extra{urex.NewEchoHandler(nil)}
	bound.Handle(h)
	bound.HandleDisconnect(t.Context(), 1)
	if calls != 1 {
		t.Fatalf("got %d callbacks for one accepted registration", calls)
	}
}

func TestCustomChildPanicPropagates(t *testing.T) {
	// A nil dereference in application code must escape even when the
	// runtime reaches the provider through a built-in container.
	type wrapper struct{ *publicRuntimeContainer }
	root := new(urex.ServeMux)
	root.HandleAny(new(wrapper))
	defer func() {
		if p := recover(); p == nil {
			t.Fatal("missing panic from RuntimeChildren")
		} else if _, ok := p.(runtime.Error); !ok {
			t.Fatalf("RuntimeChildren panic = %v", p)
		}
	}()
	if rt, _ := urex.NewRuntime(root, urex.RuntimeOptions{}); rt != nil {
		rt.Stop()
	}
}

func TestPublicRuntimeBindingContractsReachNestedHandler(t *testing.T) {
	leaf := new(publicRuntimeBinder)
	root := &publicRuntimeContainer{child: leaf}
	rt, err := urex.NewRuntime(root, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if leaf.rt != rt {
		t.Fatalf("bound runtime = %p, want %p", leaf.rt, rt)
	}
}
