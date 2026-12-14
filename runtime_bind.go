// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"reflect"
	"runtime"
)

type runtimeRef struct {
	rt *Runtime
}

func newRuntimeRef(rt *Runtime) *runtimeRef { return &runtimeRef{rt: rt} }

func (r *runtimeRef) bindRuntime(rt *Runtime) {
	if r != nil {
		r.rt = rt
	}
}

func (r *runtimeRef) get() *Runtime {
	if r == nil {
		return nil
	}
	return r.rt
}

// runtimeBinder records the owner of a built-in handler when the handler
// first joins a runtime, either at construction or through a bound mux.
// A promoted method may have a nil receiver even on a non-nil wrapper.
// Only (nil, true) denotes an available handler.
type runtimeBinder interface {
	bindRuntime(*Runtime)
	runtimeOwner() (owner *Runtime, valid bool)
}

// Embedding can expose a mux, a driver and a datagram host on the same
// handler. Give each role its own method so their bindings stay independent.
type driverProvider interface{ runtimeDriver() *Driver }
type datagramProvider interface{ runtimeDatagrams() *Datagrams }

// A bound mux may add another path to an existing service. The runtime
// fixes its service lists at construction.
func validateServiceOwner(owner, rt *Runtime) error {
	if owner == rt {
		return nil
	}
	if owner == nil {
		return ErrInvalidHandlerGraph
	}
	return ErrHandlerBound
}

// RuntimeBinder is the public late-binding contract for custom handlers that
// need the Runtime created by [NewRuntime]. Implementations must be non-nil
// pointers. BoundRuntime returns nil before binding and the assigned Runtime
// thereafter. BoundRuntime must leave the graph and bindings unchanged.
// BindRuntime records that Runtime without invoking callbacks or changing
// the graph. The runtime checks the whole graph before binding it.
//
// A bound instance belongs to one Runtime for its entire lifetime, including
// after shutdown. Construct a separate instance for another runtime. Graph
// construction and registration must be serialized with runtime use.
type RuntimeBinder interface {
	BoundRuntime() *Runtime
	BindRuntime(*Runtime)
}

// ConnFinalizer retires owned per-connection state independently of Handler
// event delivery. Implementations must be non-nil pointers reachable through
// the handler graph. Runtime calls each registered instance once when a
// connection starts closing, before HandleDisconnect and descriptor reuse,
// even if a router or middleware suppresses those handler events.
//
// FinalizeConn must tolerate a connection for which it holds no state. It must
// release only its own state, preserve views borrowed by active callbacks until
// those calls return, and neither invoke Runtime methods nor forward Handler
// events. Kernel request backing remains owned until target completion; this
// hook does not authorize its release. Standalone handlers own their cleanup.
type ConnFinalizer interface {
	FinalizeConn(Conn)
}

// connMiddleware transfers cleanup to the graph when the wrapper is
// registered. An explicit runtime or a reader of shared state can be
// present before the wrapper and its cleanup hook join the graph.
type connMiddleware struct {
	delegatingHandler
	rt         runtimeRef
	registered bool
}

func newConnMiddleware(next Handler, rt *Runtime) connMiddleware {
	return connMiddleware{delegatingHandler: delegatingHandler{next: next}, rt: runtimeRef{rt: rt}}
}

func (h *connMiddleware) bindRuntime(rt *Runtime) {
	h.rt.bindRuntime(rt)
	h.registered = true
}

func (h *connMiddleware) runtimeOwner() (*Runtime, bool) { return h.rt.get(), true }

// Poll excludes nested accepts on one runtime, so only the last visit
// can repeat. Clear it on retirement before the descriptor can be reused.
type acceptVisit struct {
	last Conn
	seen bool
}

func (v *acceptVisit) first(conn Conn) bool {
	if v.seen && v.last == conn {
		return false
	}
	v.last, v.seen = conn, true
	return true
}

func (v *acceptVisit) retire(conn Conn) {
	if v.last == conn {
		v.seen = false
	}
}

type protocolRuntime struct {
	rt         *Runtime
	visit      acceptVisit
	registered bool
}

func (p *protocolRuntime) bindRuntime(rt *Runtime) {
	if p != nil {
		p.rt = rt
		p.registered = true
	}
}

func (p *protocolRuntime) get() *Runtime {
	if p == nil {
		return nil
	}
	return p.rt
}

func firstProtocolAccept[T any](p *protocolRuntime, conn Conn, parked map[Conn]*T) bool {
	if !p.registered {
		// Standalone delivery has no graph-owned retirement hook.
		return parked[conn] == nil
	}
	return p.visit.first(conn)
}

func (p *protocolRuntime) retireAccept(conn Conn) {
	if p != nil {
		p.visit.retire(conn)
	}
}

// connDisconnectFinalizer releases connection state after Disconnect.
// Runtime invokes it after the outer callback returns, even when that callback
// suppressed delivery to the state owner.
// It must not invoke callbacks or Runtime methods.
type connDisconnectFinalizer interface {
	finalizeDisconnect(Conn)
}

// connCloseFinalizer releases state awaiting physical descriptor closure.
// The admission identifies the retired connection because HandleClose may
// replace it. This hook only discharges state; it must not resume user code.
type connCloseFinalizer interface {
	finalizeClose(Conn, *connSendState)
}

// runtimeChildrenProvider exposes the children of a built-in container.
// Embedding can promote this method to a caller's value type.
type runtimeChildrenProvider interface {
	runtimeChildren() []any
}

// RuntimeChildrenProvider exposes children held by a custom container handler
// so [NewRuntime] can bind every runtime-aware node in the accepted graph.
// Pass every child provider as a non-nil pointer, including wrappers that
// inherit child traversal by embedding a *ServeMux or *CodeDispatcher.
//
// The graph must be finite. RuntimeChildren must return stable, non-nil
// children without changing the graph or bindings. After binding, add
// children only through [ServeMux.HandleAny] or [ServeMux.Handle].
// Serialize registration with runtime use.
type RuntimeChildrenProvider interface {
	RuntimeChildren() []any
}

type runtimeNodeID struct {
	typ reflect.Type
	ptr uintptr
}

// validateRuntimeGraph checks identity and ownership before binding.
func validateRuntimeGraph(h Handler) error {
	return validateAnyRuntime(h, nil, make(map[runtimeNodeID]struct{}))
}

func validateAnyRuntime(v any, rt *Runtime, seen map[runtimeNodeID]struct{}) error {
	if v == nil {
		return ErrInvalidHandlerGraph
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if rv.IsNil() {
			return ErrInvalidHandlerGraph
		}
	}
	// Even an empty provider can gain a cycle when a mux appends it.
	if rv.Kind() != reflect.Pointer {
		switch v.(type) {
		case runtimeChildrenProvider, RuntimeChildrenProvider:
			return ErrInvalidHandlerGraph
		}
	}
	if markSeen(v, seen) {
		return nil
	}
	children, err := inspectBuiltin(v, rt)
	if err != nil {
		return err
	}
	if b, ok := v.(interface{ BindRuntime(*Runtime) }); ok {
		owner, ok := b.(RuntimeBinder)
		if !ok || rv.Kind() != reflect.Pointer {
			return ErrInvalidHandlerGraph
		}
		if bound := owner.BoundRuntime(); bound != nil && bound != rt {
			return ErrHandlerBound
		}
	}
	if _, ok := v.(ConnFinalizer); ok && rv.Kind() != reflect.Pointer {
		return ErrInvalidHandlerGraph
	}
	for _, child := range children {
		if err := validateAnyRuntime(child, rt, seen); err != nil {
			return err
		}
	}
	if cp, ok := v.(RuntimeChildrenProvider); ok {
		for _, child := range cp.RuntimeChildren() {
			if err := validateAnyRuntime(child, rt, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

// A promoted method can fault on a nil intermediate pointer before its
// receiver check runs. Only inspect urex's private accessors here. Custom
// hooks and descent into children must run outside this recovery scope.
func inspectBuiltin(v any, rt *Runtime) (children []any, err error) {
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(runtime.Error); !ok {
				panic(p)
			}
			err = ErrInvalidHandlerGraph
		}
	}()
	if b, ok := v.(runtimeBinder); ok {
		owner, valid := b.runtimeOwner()
		if !valid {
			return nil, ErrInvalidHandlerGraph
		}
		if owner != nil && owner != rt {
			return nil, ErrHandlerBound
		}
	}
	if h, ok := v.(driverProvider); ok {
		d := h.runtimeDriver()
		if d == nil || d.options.Step == nil {
			return nil, ErrInvalidHandlerGraph
		}
		if err := validateServiceOwner(d.runtime, rt); err != nil {
			return nil, err
		}
	}
	if h, ok := v.(datagramProvider); ok {
		p := h.runtimeDatagrams()
		if p == nil || len(p.inputs) == 0 || len(p.records) == 0 {
			return nil, ErrInvalidHandlerGraph
		}
		if err := validateServiceOwner(p.runtime, rt); err != nil {
			return nil, err
		}
	}
	if cp, ok := v.(runtimeChildrenProvider); ok {
		return cp.runtimeChildren(), nil
	}
	return nil, nil
}

// bindRuntimeGraph binds every reachable runtime-aware node. The graph
// must have passed validation and remained stable since that walk.
func bindRuntimeGraph(h any, rt *Runtime) {
	if h == nil || rt == nil {
		return
	}
	if rt.boundNodes == nil {
		rt.boundNodes = make(map[runtimeNodeID]struct{})
	}
	bindAnyRuntime(h, rt, rt.boundNodes)
}

// The seen set breaks cycles by typed pointer. Different handlers may
// expose the same service, so each service records its own registration.
func bindAnyRuntime(v any, rt *Runtime, seen map[runtimeNodeID]struct{}) {
	if v == nil || markSeen(v, seen) {
		return
	}
	if b, ok := v.(runtimeBinder); ok {
		b.bindRuntime(rt)
	}
	if h, ok := v.(driverProvider); ok {
		h.runtimeDriver().register(rt)
	}
	if h, ok := v.(datagramProvider); ok {
		h.runtimeDatagrams().register(rt)
	}
	if b, ok := v.(RuntimeBinder); ok {
		b.BindRuntime(rt)
	}
	if f, ok := v.(ConnFinalizer); ok {
		rt.connFinalizers = append(rt.connFinalizers, f)
	}
	if f, ok := v.(connDisconnectFinalizer); ok {
		rt.disconnectFinalizers = append(rt.disconnectFinalizers, f)
	}
	if f, ok := v.(connCloseFinalizer); ok {
		rt.closeFinalizers = append(rt.closeFinalizers, f)
	}
	if cp, ok := v.(runtimeChildrenProvider); ok {
		for _, c := range cp.runtimeChildren() {
			bindAnyRuntime(c, rt, seen)
		}
	}
	if cp, ok := v.(RuntimeChildrenProvider); ok {
		for _, c := range cp.RuntimeChildren() {
			bindAnyRuntime(c, rt, seen)
		}
	}
}

// markSeen records typed pointer values to short-circuit graph cycles. The
// dynamic type distinguishes an enclosing struct from an offset-zero child at
// the same address. Validation ensures that every node with children can
// be marked before descent. Only leaves can pass through unmarked.
func markSeen(v any, seen map[runtimeNodeID]struct{}) bool {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Kind() != reflect.Pointer || rv.IsNil() {
		return false
	}
	id := runtimeNodeID{typ: rv.Type(), ptr: rv.Pointer()}
	if _, ok := seen[id]; ok {
		return true
	}
	seen[id] = struct{}{}
	return false
}

func closeConn(ctx context.Context, rt *Runtime, conn Conn) {
	if rt == nil {
		return
	}
	if err := rt.Close(conn); err != nil {
		rt.handler.HandleError(ctx, err)
	}
}

// callbackAdmission borrows one connection for synchronous dispatch. Raw
// connections get fresh storage. Framed connections can reuse storage with a
// new endpoint generation. Retirement invalidates the borrow before callbacks
// even if outstanding I/O keeps the storage resident.
type callbackAdmission struct {
	state      *connSendState
	generation uint64
	unbound    bool
}

func borrowAdmission(rt *Runtime, conn Conn) callbackAdmission {
	state := connAdmission(rt, conn)
	if state == nil {
		return callbackAdmission{unbound: rt == nil}
	}
	return callbackAdmission{state: state, generation: state.endpoint.generation}
}

func (a callbackAdmission) live() bool {
	return a.unbound || a.state != nil && !a.state.retired && a.state.endpoint.generation == a.generation
}

func startFanout(rt *Runtime, conn Conn, count int) callbackAdmission {
	if count < 2 {
		return callbackAdmission{}
	}
	return borrowAdmission(rt, conn)
}

// The first callback has the caller's authority. Only a sibling needs a check.
func (a callbackAdmission) allows(i int) bool {
	return i == 0 || a.live()
}

// connAdmission captures the identity before a callback can close and replace
// the connection. Send storage belongs to one admission, even while idle.
func connAdmission(rt *Runtime, conn Conn) *connSendState {
	if rt == nil {
		return nil
	}
	return rt.sends[conn]
}

func connDispatchContinues(rt *Runtime, conn Conn, admission *connSendState) bool {
	if rt == nil {
		return true
	}
	// beginClose removes the open entry before marking conn closing.
	// Send storage can outlive that entry until outstanding I/O settles.
	_, open := rt.connBufs[conn]
	return open && rt.sends[conn] == admission
}

func closeConnAdmission(ctx context.Context, rt *Runtime, conn Conn, admission *connSendState) {
	if connDispatchContinues(rt, conn, admission) {
		closeConn(ctx, rt, conn)
	}
}
