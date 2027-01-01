// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"maps"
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
// the graph. The runtime validates the registration before calling any
// binding hooks. If a hook panics, the runtime cannot undo caller writes.
//
// A bound instance belongs to one Runtime for its entire lifetime, including
// after shutdown. Construct a separate instance for another runtime. Graph
// construction and registration must be serialized with runtime use.
type RuntimeBinder interface {
	BoundRuntime() *Runtime
	BindRuntime(*Runtime)
}

// A binding hook without an owner query is also a registration error.
type runtimeSetter interface{ BindRuntime(*Runtime) }

// ConnFinalizer retires owned per-connection state independently of Handler
// event delivery. Implementations must be non-nil pointers reachable through
// the handler graph. When a connection starts closing, Runtime calls each
// distinct registered pointer once before HandleDisconnect and descriptor
// reuse, even if a router or middleware suppresses those handler events.
//
// A wrapper that promotes FinalizeConn and its embedded child are distinct
// registrations if both are reachable. To give the child sole responsibility
// for cleanup, keep it in a named field and expose it via [RuntimeChildrenProvider].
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

// A wrapper can flush buffered input during error or disconnect delivery.
// Only a registered chain takes its connection lifetime from the runtime.
func (h *connMiddleware) inputLive(conn Conn) bool {
	return !h.registered || borrowAdmission(h.rt.get(), conn).live()
}

// A buffered path can revisit A after B has started. Keep each mark
// until its own retirement, even if the role finishes or a row is removed.
type acceptVisits map[Conn]struct{}

func (v acceptVisits) first(conn Conn) bool {
	if _, seen := v[conn]; seen {
		return false
	}
	v[conn] = struct{}{}
	return true
}

type protocolRuntime struct {
	rt     *Runtime
	visits acceptVisits // nil until registered with the runtime graph
}

type protocolRole interface {
	*connCont | *sessionState
	protocolAdmission() *connSendState
	discard()
}

// Running turns own their detached suspensions and observe removal on return.
func discardProtocols[T protocolRole](roles map[Conn]T) {
	for _, role := range roles {
		if role != nil {
			role.discard()
		}
	}
	clear(roles)
}

func (p *protocolRuntime) bind[T protocolRole](rt *Runtime, roles map[Conn]T) {
	if p.visits != nil {
		return
	}
	if p.rt == nil {
		// Standalone roles have no admission on the new runtime.
		discardProtocols(roles)
		p.rt = rt
	}
	p.visits = make(acceptVisits, len(roles))
	// OnAccept can start a role before Handle registers the receiver.
	// A nil entry is running. A parked close may belong to an older
	// connection that used the same descriptor.
	for conn, role := range roles {
		admission := rt.sends[conn]
		if admission != nil && admission.live() && (role == nil || role.protocolAdmission() == admission) {
			p.visits[conn] = struct{}{}
		}
	}
}

func (p *protocolRuntime) get() *Runtime {
	if p == nil {
		return nil
	}
	return p.rt
}

// Policy failure stops the endpoint before HandleError, while the connection
// is still open. Ordinary work ends there. Close completion remains eligible.
func (s *connSendState) live() bool {
	e := s.endpoint
	return !s.retired && (e.owner == nil || e.owner.live(e))
}

// Standalone roles have no runtime admission.
func protocolInputLive(admission *connSendState) bool {
	return admission == nil || admission.live()
}

// Startup and session turns use a nil entry while running. Effect replies
// keep a record for queued input and take its suspension instead.
// During a callback the turn owns the suspension. A nested disconnect
// can retire the role without claiming that suspension. When the callback
// returns, a replacement can only be absent or parked, so only the original
// turn can still be running. This relies on synchronous owner dispatch.
type protocolTurn[T any] struct {
	roles     map[Conn]*T
	conn      Conn
	rt        *Runtime
	admission *connSendState
}

// A repeated live path can forward the accept without starting another role.
// A retired path must do neither, even if it never saw the original accept.
type protocolAccept uint8

const (
	ignoreAccept protocolAccept = iota
	repeatAccept
	startProtocol
)

func (p *protocolRuntime) begin[T any](conn Conn, roles map[Conn]*T) (protocolTurn[T], protocolAccept) {
	admission := connAdmission(p.rt, conn)
	// A direct callback can reach the factory before graph registration.
	if p.rt != nil && (admission == nil || !admission.live()) {
		return protocolTurn[T]{}, ignoreAccept
	}
	if p.visits != nil {
		if !p.visits.first(conn) {
			return protocolTurn[T]{}, repeatAccept
		}
	} else if _, exists := roles[conn]; exists {
		return protocolTurn[T]{}, repeatAccept
	}
	return enterProtocol(p.rt, conn, roles, admission), startProtocol
}

func enterProtocol[T any](rt *Runtime, conn Conn, roles map[Conn]*T, admission *connSendState) protocolTurn[T] {
	roles[conn] = nil
	return protocolTurn[T]{roles, conn, rt, admission}
}

func (t protocolTurn[T]) active() bool {
	role, exists := t.roles[t.conn]
	return exists && role == nil
}

func (t protocolTurn[T]) live() bool {
	return t.active() && connDispatchContinues(t.rt, t.conn, t.admission)
}

// leave returns false if a callback retired this turn. Leave a replacement
// alone even when it is waiting for the same operation.
func (t protocolTurn[T]) leave() bool {
	if !t.active() {
		return false
	}
	delete(t.roles, t.conn)
	return true
}

func (p *protocolRuntime) retireAccept(conn Conn) {
	if p != nil {
		delete(p.visits, conn)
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
// children without changing the graph or bindings. After binding, keep
// receivers and their dependencies in place, including embedded pointers.
// Add children only through [ServeMux.HandleAny] or [ServeMux.Handle].
// Late registration can skip providers already installed on that runtime.
// Serialize registration with runtime use.
type RuntimeChildrenProvider interface {
	RuntimeChildren() []any
}

// Keep typed pointers for the runtime's lifetime, even if the mux copy
// that registered them goes away.
type runtimeNodes map[any]struct{}

// A value embedding a service pointer can still expose the service.
// A value embedding the service itself loses its pointer methods.
func losesRole[Role any](v any, ptr reflect.Type) bool {
	_, present := v.(Role)
	return !present && ptr.Implements(reflect.TypeFor[Role]())
}

// A value can forward callbacks even when only its pointer exposes their
// dependencies. The method set of *T includes both receiver forms. Only
// structs can promote methods without declaring any of their own.
func requiresRuntimePointer(v any, t reflect.Type) bool {
	if t.Kind() != reflect.Struct && t.PkgPath() == "" {
		return false
	}
	ptr := reflect.PointerTo(t)
	return ptr.Implements(reflect.TypeFor[RuntimeChildrenProvider]()) ||
		ptr.Implements(reflect.TypeFor[runtimeSetter]()) ||
		ptr.Implements(reflect.TypeFor[ConnFinalizer]()) ||
		ptr.Implements(reflect.TypeFor[runtimeChildrenProvider]()) ||
		losesRole[runtimeBinder](v, ptr) ||
		losesRole[driverProvider](v, ptr) ||
		losesRole[datagramProvider](v, ptr)
}

// Record first visits in binding order. Installed pointers already cover
// their descendants. A bound mux installs each addition before publishing it.
func (seen runtimeNodes) inspect(v any, rt *Runtime, record func(any)) error {
	if v == nil {
		return ErrInvalidHandlerGraph
	}
	rv := reflect.ValueOf(v)
	kind := rv.Kind()
	if kind == reflect.Pointer {
		if rv.IsNil() {
			return ErrInvalidHandlerGraph
		}
		if rt != nil {
			if _, bound := rt.boundNodes[v]; bound {
				return nil
			}
		}
		if seen.markPointer(v) {
			return nil
		}
	} else {
		switch kind {
		case reflect.Chan, reflect.Func, reflect.Map, reflect.Slice, reflect.UnsafePointer:
			if rv.IsZero() {
				return ErrInvalidHandlerGraph
			}
		}
		if requiresRuntimePointer(v, rv.Type()) {
			return ErrInvalidHandlerGraph
		}
		// Only a value with a promoted built-in role has work left.
		switch v.(type) {
		case runtimeBinder, driverProvider, datagramProvider, connDisconnectFinalizer, connCloseFinalizer:
		default:
			return nil
		}
	}
	children, err := inspectBuiltin(v, rt)
	if err != nil {
		return err
	}
	if b, ok := v.(runtimeSetter); ok {
		owner, ok := b.(RuntimeBinder)
		if !ok {
			return ErrInvalidHandlerGraph
		}
		if bound := owner.BoundRuntime(); bound != nil && bound != rt {
			return ErrHandlerBound
		}
	}
	if record != nil {
		record(v)
	}
	for _, child := range children {
		if err := seen.inspect(child, rt, record); err != nil {
			return err
		}
	}
	if cp, ok := v.(RuntimeChildrenProvider); ok {
		for _, child := range cp.RuntimeChildren() {
			if err := seen.inspect(child, rt, record); err != nil {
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
	// Only the constructor's receiver owns the service. A copy can carry
	// the same runtime pointer without a slot in its service list.
	if h, ok := v.(driverProvider); ok {
		d := h.runtimeDriver()
		if d == nil || d.self != d {
			return nil, ErrInvalidHandlerGraph
		}
		if err := validateServiceOwner(d.runtime, rt); err != nil {
			return nil, err
		}
	}
	if h, ok := v.(datagramProvider); ok {
		p := h.runtimeDatagrams()
		if p == nil || p.self != p {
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

func (rt *Runtime) bindRegistration(h any) error {
	nodes := make(runtimeNodes)
	var local [8]any
	order := local[:0]
	err := nodes.inspect(h, rt, func(v any) { order = append(order, v) })
	if err != nil {
		return err
	}
	rt.bindRuntimeNodes(order)
	maps.Copy(rt.boundNodes, nodes)
	return nil
}

// Finish caller hooks before installing any internal state. A panic must
// leave no finalizer or mark for a partially installed subtree.
func (rt *Runtime) bindRuntimeNodes(order []any) {
	for _, v := range order {
		if b, ok := v.(RuntimeBinder); ok {
			b.BindRuntime(rt)
		}
	}
	for _, v := range order {
		bindRuntimeNode(v, rt)
	}
}

// Different handlers may expose the same service, so each service
// records its own registration.
func bindRuntimeNode(v any, rt *Runtime) {
	if b, ok := v.(runtimeBinder); ok {
		b.bindRuntime(rt)
	}
	if h, ok := v.(driverProvider); ok {
		h.runtimeDriver().register(rt)
	}
	if h, ok := v.(datagramProvider); ok {
		h.runtimeDatagrams().register(rt)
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
}

// markPointer reports a repeat visit to a non-nil pointer.
// Interface equality distinguishes a container from its offset-zero child,
// and the pointer keeps the address from being reused while marked.
func (seen runtimeNodes) markPointer(v any) bool {
	if _, ok := seen[v]; ok {
		return true
	}
	seen[v] = struct{}{}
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
	return a.unbound || a.state != nil && a.state.endpoint.generation == a.generation && a.state.live()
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
	// beginClose retires the admission before invoking callbacks.
	return rt == nil || admission != nil && rt.sends[conn] == admission && admission.live()
}

func closeConnAdmission(ctx context.Context, rt *Runtime, conn Conn, admission *connSendState) {
	if connDispatchContinues(rt, conn, admission) {
		closeConn(ctx, rt, conn)
	}
}
