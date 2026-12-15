// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"context"
	"errors"
	"net"
	"time"
	"unsafe"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/spin"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

const (
	stopDrainTimeout = time.Second

	// DefaultMaxPendingSendBytes bounds copied outbound data retained for one
	// connection, including the send currently in flight.
	DefaultMaxPendingSendBytes = 1 << 20

	// DefaultMaxPendingSends bounds logical outbound messages retained for one
	// connection, including the send currently in flight.
	DefaultMaxPendingSends = 256
)

type runtimeRouteKind uint8

const (
	runtimeRouteAccept runtimeRouteKind = iota + 1
	runtimeRouteRecv
	runtimeRouteSend
	runtimeRouteConnect
	runtimeRouteTimerRead
	runtimeRouteCancel
)

type runtimeCompletionRoute struct {
	kind          runtimeRouteKind
	fd            int32
	readBuffer    *byte         // Traced receive backing until the target's terminal CQE.
	cancelPeer    takt.Token    // Accepted cancel token on a target, target token on its cancel.
	retiredTarget *uring.ExtSQE // Target identity held until its cancel CQE.
}

// RuntimeOptions configures a [Runtime].
type RuntimeOptions struct {
	// Policy optionally binds bounded admission, typed local state, budgets
	// and deadlines to this owner. Construct it with NewPolicy. Existing
	// Handler middleware remains ordered independently of mandatory policy.
	Policy RuntimePolicy
	// Framed selects native bounded BinaryStream I/O. It requires Policy with
	// matching resident capacity, replaces raw Send, HandleData, and
	// HandleWritten with typed Framed output and chunk capabilities, and
	// rejects RegisterTimer and a second listener.
	Framed *Framed
	// Stream selects bounded raw byte I/O. It requires Policy with matching
	// resident capacity, is mutually exclusive with Framed, replaces raw Send,
	// HandleData, and HandleWritten with ByteStream capabilities, and rejects
	// RegisterTimer and a second listener.
	Stream *ByteStream

	// MaxCompletions is the maximum CQEs polled per iteration.
	MaxCompletions int

	// ReadBufferSize is the per-connection handler receive buffer size in bytes.
	// NewRuntime aligns it to the smallest fitting iobuf tier size via
	// [AlignBufferSize].
	ReadBufferSize int

	// ListenBacklog is the TCP listen backlog.
	ListenBacklog int

	// MaxConnections is the requested number of pre-allocated read-buffer
	// slots for handler I/O. Framed and Stream use their provider input buffers.
	// The underlying [ReadPool] rounds this value up to a power of two,
	// and pool exhaustion falls back to an owned allocation. This option is
	// not a connection-admission limit; use [MaxConnectionsMiddleware] for
	// that policy. Zero disables pooling.
	MaxConnections int

	// MaxPendingSendBytes is the maximum copied outbound payload retained for
	// one connection. An arena of this size is allocated at connection admission
	// and retained until retirement. Non-positive values use
	// DefaultMaxPendingSendBytes.
	MaxPendingSendBytes int

	// MaxPendingSends is the maximum number of logical sends retained for one
	// connection. The record ring is allocated at connection admission and
	// reused for every send. Non-positive values use DefaultMaxPendingSends.
	MaxPendingSends int

	// Options are passed through to uring.New. Outside the ordinary pool,
	// Runtime owns one context for queued stream writes and one for
	// cancellation. Its datagram hosts share the cancellation context.
	Options []func(*uring.Options)
}

// DefaultRuntimeOptions returns sensible defaults.
// ReadBufferSize is set to the medium iobuf tier (8 KiB).
func DefaultRuntimeOptions() RuntimeOptions {
	return RuntimeOptions{
		MaxCompletions:      defaultMaxCompletions,
		ReadBufferSize:      AlignBufferSize(4096),
		ListenBacklog:       128,
		MaxPendingSendBytes: DefaultMaxPendingSendBytes,
		MaxPendingSends:     DefaultMaxPendingSends,
	}
}

// Runtime is the policyful io_uring-backed event loop above [Backend].
// It manages listeners, connections, timers, and dispatches events to a
// [Handler] through the standard ServeMux/Middleware pipeline.
// Completion routes are stored in an internally sharded token table owned by
// the event-loop goroutine.
// When configured with MaxConnections, connection read buffers are
// drawn from a pre-allocated code.hybscloud.com/iobuf pool.
// Call Runtime methods and handle its callbacks on the same goroutine;
// Runtime is not safe for concurrent use.
type Runtime struct {
	backend              *Backend
	ring                 *uring.Uring
	handler              Handler
	opts                 RuntimeOptions
	boundNodes           runtimeNodes
	trackingVisits       map[any]*acceptVisit
	connFinalizers       []ConnFinalizer
	disconnectFinalizers []connDisconnectFinalizer
	closeFinalizers      []connCloseFinalizer
	drivers              []*Driver // live drivers in registration order
	datagrams            []*Datagrams
	packetRoutes         *tokenRouteTable[packetRoute]

	routes              *tokenRouteTable[runtimeCompletionRoute]
	connBufs            map[Conn][]byte
	closing             map[Conn]struct{}
	sends               map[Conn]*connSendState
	listeners           map[Listener]struct{}
	pendingConns        map[Conn]struct{}
	pendingConnectAddrs map[Conn]*net.TCPAddr
	pendingConnectRetry map[Conn]struct{}
	pending             [rawDirections]retryQueue
	pendingAccept       map[Listener]struct{}
	pendingTimer        map[int]struct{}
	retiringTimers      map[int]struct{}
	readPool            *ReadPool
	timers              *timerState
	nextSendReceipt     sendReceipt
	writtenCompletion   effectWrite

	// Internal test hooks. Production runtimes leave these nil.
	acceptStarter    func(Listener) error
	connectStarter   func(Conn) error
	recvStarter      func(Conn) error
	sendStarter      func(Conn) error
	closeStarter     func(Conn) error
	timerReadStarter func(*timerEntry) error
	cancelStarter    func(takt.Token) (takt.Token, error)
	idleWait         func(*runtimeWait)

	ctx            context.Context
	cancel         context.CancelFunc
	dispatchActive bool
	// stopRequested defers handler-initiated shutdown until the outer runtime
	// dispatch has finished its callbacks.
	stopRequested  bool
	shutdownActive bool
	// pollDraining lets the external owner continue a callback-requested stop
	// one round at a time. An explicit Shutdown takes over the drain.
	pollDraining bool
	stopped      bool
	// stopComplete distinguishes a terminally released runtime from a stop
	// request whose bounded route drain must be retried.
	stopComplete bool

	// Private contexts have a nonzero token until their last reference
	// retires. Raw retries and native writes use the same reserve.
	writeSQE  uring.ExtSQE
	cancelSQE uring.ExtSQE
}

// resolveBindings checks the whole graph without claiming it. ByteStream
// shares the binding of its underlying Framed storage.
func (opts RuntimeOptions) resolveBindings(handler Handler, nodes runtimeNodes, record func(any)) (*policyState, *Framed, error) {
	if err := nodes.inspect(handler, nil, record); err != nil {
		return nil, nil, err
	}
	f := opts.Framed
	if opts.Stream != nil {
		if f != nil || opts.Stream.storage == nil {
			return nil, nil, ErrInvalidParam
		}
		f = opts.Stream.storage
	}
	var p *policyState
	if opts.Policy != nil {
		p = opts.Policy.policyState()
		if p == nil || len(p.slots) == 0 {
			return nil, nil, ErrInvalidParam
		}
		if p.runtime != nil {
			return nil, nil, ErrHandlerBound
		}
	}
	if f != nil {
		if p == nil || len(f.conns) != len(p.slots) {
			return nil, nil, ErrInvalidParam
		}
		if f.runtime != nil {
			return nil, nil, ErrHandlerBound
		}
		if f.options.Messages > 0 {
			// Before binding, all claims are free. Assembly needs two ordinary
			// claims and one control claim.
			if p.ordinaryFree < 0 || p.claims[p.ordinaryFree].next < 0 || p.controlFree < 0 {
				return nil, nil, ErrInvalidParam
			}
			minimum := Resources{Bytes: f.options.InputBlocks * 8192, Blocks: f.options.InputBlocks,
				Requests: 2, Records: 1, Spans: inputEnvelope(f.options.MaxMessage), Waiters: 1}
			if !minimum.fits(p.budget.sub(p.controlReserve)) ||
				!(Resources{Requests: 2}).fits(p.controlReserve) ||
				!policyAllocationFits(3*len(p.slots), unsafe.Sizeof(policyDeadline{})) {
				return nil, nil, ErrInvalidParam
			}
		}
	}
	return p, f, nil
}

// NewRuntime creates a Runtime with the given handler and options.
// The uring ring is created and started internally. Built-in runtime-aware
// handlers and middlewares in the supplied handler graph are bound to the new
// Runtime before the constructor returns. Callers must eventually call
// [Runtime.Stop] to release listeners, timers, connection state, and the
// underlying ring. A nil Handler uses [NoopHandler].
//
// NewRuntime checks the graph and providers before calling ring options and
// again after they run. [ErrHandlerBound] rejects a handler node, Policy,
// Framed, or ByteStream bound to another runtime, including one claimed
// during setup. Rejection preserves existing bindings. Bindings remain
// exclusive after shutdown.
//
// Custom [RuntimeBinder] implementations must expose their owner through
// BoundRuntime. Reachable [ConnFinalizer] instances are registered for
// mandatory connection cleanup.
//
// Pass child providers, binders and finalizers as non-nil pointers.
// [ErrInvalidHandlerGraph] rejects a value even when only its pointer
// implements [RuntimeChildrenProvider], [RuntimeBinder] or [ConnFinalizer].
// It also rejects typed nil nodes, nil pointers on the path to a built-in
// receiver, uninitialized or copied services and struct values that lose
// built-in child traversal, runtime binding or a service. Use the original
// [Driver] and [Datagrams] pointers. Zero-value [EchoHandler], [ForwardHandler],
// [EffHandler] and [SessionHandler] instances are also invalid. Pass nil
// as the runtime to their constructors to defer binding. See
// [RuntimeChildrenProvider].
// [ErrInvalidParam] rejects conflicting, uninitialized, mismatched, or
// under-budget Policy, Framed, and Stream options.
func NewRuntime(handler Handler, opts RuntimeOptions) (result *Runtime, err error) {
	if handler == nil {
		handler = NoopHandler{}
	}
	nodes := make(runtimeNodes)
	var local [8]any
	order := local[:0]
	record := func(v any) { order = append(order, v) }
	// Only the final inspection supplies the binding order.
	first := record
	if len(opts.Options) != 0 {
		first = nil
	}
	policy, storage, err := opts.resolveBindings(handler, nodes, first)
	if err != nil {
		return nil, err
	}
	if opts.MaxCompletions < 1 {
		opts.MaxCompletions = defaultMaxCompletions
	}
	if opts.ReadBufferSize < 1 {
		opts.ReadBufferSize = AlignBufferSize(4096)
	} else {
		opts.ReadBufferSize = AlignBufferSize(opts.ReadBufferSize)
	}
	if opts.ListenBacklog < 1 {
		opts.ListenBacklog = 128
	}
	if opts.MaxPendingSendBytes < 1 {
		opts.MaxPendingSendBytes = DefaultMaxPendingSendBytes
	}
	if opts.MaxPendingSends < 1 {
		opts.MaxPendingSends = DefaultMaxPendingSends
	}

	backend, err := NewBackend(runtimeBackendOptions(opts))
	if err != nil {
		return nil, err
	}
	ring := backend.Ring()
	// Ownership transfers only on a successful return. A custom hook can
	// panic during validation or binding while the ring is still idle.
	defer func() {
		if result == nil {
			err = joinRuntimeErrors(err, ring.Stop())
		}
	}()
	if len(opts.Options) != 0 {
		// A caller option can register handlers or construct another runtime.
		// The ring is still idle and no binding has been published.
		clear(nodes)
		policy, storage, err = opts.resolveBindings(handler, nodes, record)
		if err != nil {
			return nil, err
		}
	}
	opts.Framed = storage

	rt := &Runtime{
		backend:             backend,
		ring:                ring,
		handler:             handler,
		opts:                opts,
		routes:              newTokenRouteTable[runtimeCompletionRoute](),
		connBufs:            make(map[Conn][]byte),
		closing:             make(map[Conn]struct{}),
		sends:               make(map[Conn]*connSendState),
		listeners:           make(map[Listener]struct{}),
		pendingConns:        make(map[Conn]struct{}),
		pendingConnectAddrs: make(map[Conn]*net.TCPAddr),
		pendingConnectRetry: make(map[Conn]struct{}),
		pendingAccept:       make(map[Listener]struct{}),
		pendingTimer:        make(map[int]struct{}),
		retiringTimers:      make(map[int]struct{}),
		timers:              newTimerState(),
	}

	if opts.Framed == nil && opts.MaxConnections > 0 {
		tier := TierByBufSize(opts.ReadBufferSize)
		rt.readPool = NewReadPool(opts.MaxConnections, tier)
	}
	rt.bindRuntimeNodes(order)
	rt.boundNodes = nodes
	if len(rt.datagrams) > 0 {
		rt.packetRoutes = newBoundedTokenRouteTable[packetRoute](4 * len(rt.datagrams))
	}
	if policy != nil {
		policy.runtime = rt
	}
	if opts.Framed != nil {
		opts.Framed.runtime = rt
		if opts.Framed.options.AssemblyTimeout > 0 {
			policy.assemblyDeadlines()
		}
		rt.routes = newBoundedTokenRouteTable[runtimeCompletionRoute](4*len(opts.Framed.conns) + 2)
		// Provision owner maps before the first native receive or cancellation.
		n := max(9, 2*len(opts.Framed.conns))
		rt.connBufs = make(map[Conn][]byte, n)
		rt.sends = make(map[Conn]*connSendState, n)
		rt.closing = make(map[Conn]struct{}, n)
	}

	return rt, nil
}

func runtimeBackendOptions(opts RuntimeOptions) BackendOptions {
	return BackendOptions{
		MaxCompletions: opts.MaxCompletions,
		Options:        opts.Options,
	}
}

// Ring returns the underlying Uring instance for advanced use. Runtime owns
// this ring; callers should release it through [Runtime.Stop], not by stopping
// the returned ring directly.
func (r *Runtime) Ring() *uring.Uring { return r.ring }

// Listen creates a TCP listener on the given network and address,
// then starts multishot accept. The network must be "tcp", "tcp4", or "tcp6".
// A "tcp6" listener accepts only IPv6 connections, including on a wildcard address.
// Host and service names are resolved synchronously before socket setup. To
// avoid hostname and service lookup on the event loop, pass a numeric IP and port.
//
// Returns ErrClosed if the Runtime is stopping or stopped, or ErrInvalidParam
// when a Framed or ByteStream runtime already has a listener or address cannot
// be converted to a TCP sockaddr. May be called before [Runtime.Start]; in
// that case multishot accept is armed under context.Background and
// HandleListen also fires under context.Background (see [Runtime.ListenFD]).
func (r *Runtime) Listen(network, address string) error {
	if r.opts.Framed != nil && len(r.listeners) != 0 {
		return ErrInvalidParam
	}
	if r.isStopping() {
		return ErrClosed
	}
	addr, err := net.ResolveTCPAddr(network, address)
	if err != nil {
		return err
	}

	isIPv6 := normalizeListenTCPAddr(network, addr)
	s, err := sock.NewNetTCPSocket(isIPv6)
	if err != nil {
		return err
	}

	if network == "tcp6" {
		if err := sock.SetIPv6Only(s.FD(), true); err != nil {
			s.Close()
			return err
		}
	}
	if err := sock.SetReuseAddr(s.FD(), true); err != nil {
		s.Close()
		return err
	}

	sa := sock.TCPAddrToSockaddr(addr)
	if sa == nil {
		s.Close()
		return ErrInvalidParam
	}
	if err := s.Bind(sa); err != nil {
		s.Close()
		return err
	}

	if err := s.Listen(r.opts.ListenBacklog); err != nil {
		s.Close()
		return err
	}

	fd := s.FD().Raw()
	if err := r.ListenFD(fd); err != nil {
		s.Close()
		return err
	}
	return nil
}

func normalizeListenTCPAddr(network string, addr *net.TCPAddr) bool {
	if len(addr.IP) == 0 {
		if network == "tcp4" {
			addr.IP = net.IPv4zero
		} else {
			addr.IP = net.IPv6unspecified
		}
	}
	return addr.IP.To4() == nil
}

// ListenFD starts accepting connections on an already-listening socket fd.
// On success, Runtime takes ownership, makes fd non-blocking, and closes it
// when the listener retires. The caller must not close or perform independent
// I/O on the transferred descriptor. [ErrDrainTimeout] retains that ownership;
// retry shutdown on the same goroutine. Terminal shutdown closes fd rather
// than returning an open descriptor to the caller. If setup fails, Runtime
// restores the original blocking mode and does not take ownership. ListenFD
// invokes HandleListen synchronously, using context.Background before Start.
// Callback shutdown is deferred until the outer runtime dispatch returns.
// Once setup succeeds, ListenFD returns nil even if deferred shutdown fails;
// HandleError receives shutdown errors. An incomplete drain retains ownership
// and requires a later Shutdown retry. Returns ErrInvalidParam when a Framed or
// ByteStream runtime already has a listener, or ErrClosed if the Runtime is
// stopping or stopped.
func (r *Runtime) ListenFD(fd int32) error {
	if r.opts.Framed != nil && len(r.listeners) != 0 {
		return ErrInvalidParam
	}
	if r.isStopping() {
		return ErrClosed
	}
	listenerFD := iofd.NewFD(int(fd))
	flags, errno := zcall.Syscall4(iofd.SYS_FCNTL, uintptr(fd), iofd.F_GETFL, 0, 0)
	if errno != 0 {
		if errno == uintptr(zcall.EBADF) {
			return iofd.ErrClosed
		}
		return zcall.Errno(errno)
	}
	changedNonblock := flags&iofd.O_NONBLOCK == 0
	if changedNonblock {
		if err := listenerFD.SetNonblock(true); err != nil {
			return err
		}
	}
	listener := Listener(fd)
	ctx := r.runtimeContext()
	r.listeners[listener] = struct{}{}
	if err := r.startAccept(listener); err != nil {
		delete(r.listeners, listener)
		if changedNonblock {
			if restoreErr := listenerFD.SetNonblock(false); restoreErr != nil {
				return errors.Join(err, restoreErr)
			}
		}
		return err
	}
	ownsDispatch := !r.dispatchActive
	if ownsDispatch {
		r.dispatchActive = true
	}
	r.handler.HandleListen(ctx, listener)
	if ownsDispatch {
		// Admission already transferred ownership. Shutdown reports its own
		// errors; returning them here would misclassify admission as failed.
		_ = r.finishDispatch(nil)
	}
	return nil
}

// RegisterTimer creates a periodic timer that fires HandleTicked at the
// given interval. Timer resources are released at terminal [Runtime.Stop] or
// [Runtime.Shutdown] completion; caller must not reference the returned id
// after that terminal completion.
//
// Returns ErrClosed if the Runtime is stopping or stopped, or ErrInvalidParam if
// interval is not positive or the Runtime uses Framed or ByteStream. May be
// called before [Runtime.Start]. Timer ids are not reused within the same
// Runtime instance, so calling [Runtime.RemoveTimer] does not free its id for
// a later RegisterTimer.
func (r *Runtime) RegisterTimer(interval time.Duration) (int, error) {
	if r.opts.Framed != nil {
		return 0, ErrInvalidParam
	}
	if r.isStopping() {
		return 0, ErrClosed
	}
	if interval <= 0 {
		return 0, ErrInvalidParam
	}
	id, entry, err := r.timers.register(interval)
	if err != nil {
		return 0, err
	}
	if err := r.submitTimerRead(entry); err != nil {
		r.timers.remove(id)
		return 0, err
	}
	return id, nil
}

// RemoveTimer stops and retires the timer with the given id. Its timerfd stays
// open through the terminal read completion. An outstanding cancellation holds
// the read's kernel token until its own completion. Shutdown requested by an
// error callback is deferred until the outer runtime dispatch finishes.
func (r *Runtime) RemoveTimer(id int) {
	if r.dispatchActive || r.shutdownActive {
		r.removeTimer(id)
		return
	}
	r.dispatchActive = true
	r.removeTimer(id)
	_ = r.finishDispatch(nil)
}

func (r *Runtime) removeTimer(id int) {
	ctx := r.runtimeContext()
	if !r.beginTimerClose(ctx, id) && !r.isTimerRetiring(id) {
		return
	}
	if _, err := r.progressTimerClose(id); err != nil {
		r.handler.HandleError(ctx, err)
	}
}

// Send submits an asynchronous send operation on the connection.
// Runtime-owned copies preserve caller safety and per-connection send order;
// completion triggers HandleWritten once the full logical buffer is written.
// Runtime copies data before submit; caller may reuse data after Send returns.
// Send storage is provisioned at connection admission and reused without
// per-send allocation. A payload that wraps around the arena is submitted in
// two ordered segments and still produces one logical HandleWritten event.
//
// Returns:
//   - ErrFramedOnly when the runtime uses Framed or ByteStream. Use
//     [Framed.TrySend] or [ByteStream.TrySend] on those profiles.
//   - ErrInvalidParam if data is empty.
//   - ErrClosed if the Runtime is stopping or stopped, or the connection is
//     unknown or already closing.
//   - ErrNotConnected if the connection is still waiting for its connect CQE.
//   - ErrPolicyGuard or ErrDeadline when the configured policy rejects the
//     send or the endpoint's deadline expires. Policy reports the failure
//     through HandleError before disconnecting the destination.
//   - ErrSendQueueFull when accepting data would exceed MaxPendingSendBytes or
//     MaxPendingSends. Rejection occurs before copying. A payload exceeding
//     the byte limit can never fit. For a payload within the limit, retry
//     after HandleWritten and check the result.
//   - ErrWouldBlock when an earlier sender is waiting or no submission slot
//     or ordinary request context is available for an idle queue's first segment.
//     The runtime has accepted the data. Subsequent [Runtime.Poll]
//     calls retry submission while the connection remains open. The caller
//     must not resubmit the same logical send.
func (r *Runtime) Send(conn Conn, data []byte) error {
	_, err, _ := r.send(conn, data, nil)
	return err
}

// The last result records whether this call already delivered its failure to HandleError.
func (r *Runtime) send(conn Conn, data []byte, handler *EffHandler) (sendReceipt, error, bool) {
	if r.opts.Framed != nil {
		return 0, ErrFramedOnly, false
	}
	if len(data) == 0 {
		return 0, ErrInvalidParam, false
	}
	if r.isStopping() || r.isClosing(conn) {
		return 0, ErrClosed, false
	}
	if _, ok := r.connBufs[conn]; !ok {
		return 0, ErrClosed, false
	}
	if _, ok := r.pendingConns[conn]; ok {
		return 0, ErrNotConnected, false
	}
	state := r.sends[conn]
	if r.opts.Policy != nil {
		if err := r.opts.Policy.check(state.endpoint, SendFrontier, time.Now()); err != nil {
			reported := r.opts.Policy.policyState().abort(state.endpoint, err)
			return 0, err, reported
		}
	}
	if !state.canEnqueue(len(data)) {
		return 0, ErrSendQueueFull, false
	}
	var receipt sendReceipt
	if handler != nil {
		receipt = r.allocateSendReceipt()
	}
	wasIdle := state.items == 0
	state.enqueue(data, handler, receipt)
	if !wasIdle {
		return receipt, nil, false
	}

	if err := r.submitSend(conn, state); err != nil {
		if errors.Is(err, ErrWouldBlock) {
			// Retain the accepted data for Poll to retry submission.
			// ErrWouldBlock reports backpressure; the caller must not repeat
			// the logical send.
			r.queueRaw(rawSend, conn, state)
			return receipt, err, false
		}
		reported := r.stopExpiredEndpoint(conn, err)
		if !reported {
			state.reset()
		}
		return receipt, err, reported
	}
	return receipt, nil, false
}

func (r *Runtime) allocateSendReceipt() sendReceipt {
	r.nextSendReceipt++
	if r.nextSendReceipt == 0 {
		r.nextSendReceipt++
	}
	return r.nextSendReceipt
}

// Connect submits an asynchronous outbound TCP connect.
// Host and service names are resolved synchronously before submission. To
// avoid hostname and service lookup on the event loop, pass a numeric IP and port.
//
// The returned Conn is pending: it must not be used as the target of
// [Runtime.Send] until HandleConnect has been delivered. Send returns
// [ErrNotConnected] while the connection is pending. If the connect CQE
// reports failure the Conn is invalidated and HandleDisconnect follows; the
// caller should treat the Conn as dead in that case. With a bound policy,
// HandleError can use the returned outbound permit for a replacement if
// another resident slot is available.
//
// Returns ErrClosed if the Runtime is stopping or stopped. On a failed SQE
// submission the underlying socket fd is closed before the error propagates.
func (r *Runtime) Connect(network, address string) (Conn, error) {
	if r.isStopping() {
		return 0, ErrClosed
	}
	addr, err := net.ResolveTCPAddr(network, address)
	if err != nil {
		return 0, err
	}

	isIPv6 := normalizeConnectTCPAddr(network, addr)
	var endpoint Endpoint
	if r.opts.Policy != nil {
		endpoint, err = r.opts.Policy.admit(Admission{Conn: -1, Listener: -1, Outbound: true})
		if err != nil {
			return 0, err
		}
	}
	s, err := sock.NewNetTCPSocket(isIPv6)
	if err != nil {
		if endpoint.owner != nil {
			endpoint.owner.rollback(endpoint)
		}
		return 0, err
	}

	conn := Conn(s.FD().Raw())
	// Framed preparation can call HandleError before the socket is attached.
	// A shutdown requested there must wait for this Connect to discharge its admission.
	if r.opts.Framed != nil && !r.dispatchActive {
		r.dispatchActive = true
		defer r.finishDispatch(nil)
	}
	if err := r.openEndpoint(conn, endpoint); err != nil {
		s.Close()
		if endpoint.owner != nil {
			endpoint.owner.rollback(endpoint)
		}
		return 0, err
	}
	if r.pendingConns == nil {
		r.pendingConns = make(map[Conn]struct{})
	}
	r.pendingConns[conn] = struct{}{}
	if r.pendingConnectAddrs == nil {
		r.pendingConnectAddrs = make(map[Conn]*net.TCPAddr)
	}
	r.pendingConnectAddrs[conn] = addr

	if err := r.submitConnect(conn); err != nil {
		delete(r.connBufs, conn)
		delete(r.sends, conn)
		delete(r.pendingConns, conn)
		delete(r.pendingConnectAddrs, conn)
		delete(r.pendingConnectRetry, conn)
		s.Close()
		if r.opts.Framed != nil {
			r.opts.Framed.settled(&r.opts.Framed.conns[endpoint.slot])
		}
		if endpoint.owner != nil {
			endpoint.owner.rollback(endpoint)
		}
		return 0, err
	}
	return conn, nil
}

func normalizeConnectTCPAddr(network string, addr *net.TCPAddr) bool {
	if len(addr.IP) == 0 {
		if network == "tcp6" {
			addr.IP = net.IPv6unspecified
		} else {
			addr.IP = net.IPv4zero
		}
	}
	return addr.IP.To4() == nil
}

// Close begins terminal retirement of the connection. Registered
// [ConnFinalizer] instances retire their owned state before HandleDisconnect
// is delivered. Context metadata remains available during delegated Disconnect;
// Runtime removes remaining metadata and discards ordinary effect/session
// suspensions after the root callback returns, even if delivery was suppressed.
// Runtime then cancels and observes every live receive, send, or connect target
// before closing the descriptor and delivering HandleClose.
// Effects waiting for close completion remain until that callback;
// afterward, any remaining waiter for the retired connection is discarded
// without resumption. The call that begins retirement delivers HandleClose
// before returning if all connection targets and, for Framed and ByteStream,
// their cancellation requests have settled. A repeated Close during
// HandleDisconnect can return before the descriptor closes.
// A nil result does not imply that live targets have settled; continue driving
// Poll or Shutdown to complete retirement. New sends are rejected immediately.
//
// Callbacks cannot advance Poll recursively: it returns ErrWouldBlock after
// Start or ErrNotStarted before Start. A callback's Shutdown returns
// ErrWouldBlock and defers shutdown until the outer runtime dispatch finishes.
// An external Close returns any deferred shutdown error along with its own
// close error.
func (r *Runtime) Close(conn Conn) error {
	if r.dispatchActive || r.shutdownActive {
		return r.disconnectConn(r.runtimeContext(), conn)
	}
	r.dispatchActive = true
	return r.finishDispatch(r.disconnectConn(r.runtimeContext(), conn))
}

// Start binds ctx to the Runtime and arms the event loop. It does not
// perform any submissions; queue listeners with [Runtime.Listen] or
// [Runtime.ListenFD] (either before or after Start). Then drive
// [Runtime.Poll] in the same goroutine until [Runtime.Stop].
//
// If [Runtime.Listen] / [Runtime.ListenFD] is called before Start the
// listener uses context.Background until Start binds a real ctx.
//
// Start, Poll, Stop, and Shutdown must be called from the same goroutine.
//
// Returns ErrAlreadyStarted if a context is already bound. Returns ErrClosed
// once shutdown is requested, including while its drain is incomplete. An
// incomplete drain retains the lifecycle for a same-goroutine shutdown retry;
// it does not permit another Start. Callers must construct a new Runtime via
// [NewRuntime] for a fresh lifecycle after terminal shutdown.
func (r *Runtime) Start(ctx context.Context) error {
	if r.isStopping() {
		return ErrClosed
	}
	if r.ctx != nil {
		return ErrAlreadyStarted
	}
	r.ctx, r.cancel = context.WithCancel(ctx)
	return nil
}

// Poll processes one batch of ready completions. Useful after [Runtime.Start]
// when integrating the Runtime into an external event loop instead of calling
// [Runtime.Run]. Must be called from the same goroutine as Start, Stop, and
// Shutdown.
// Even when no CQE is reaped, Poll returns nil if it advances a closing
// connection or timer, admits or retires deferred work, expires a policy
// deadline, advances native stream or datagram work, steps a ready or due
// driver, or accepts a callback stop request whose initial drain round has no
// error. Poll returns [ErrWouldBlock] when no completion or owner work made
// progress, or on reentry.
// If a callback requests shutdown, Poll begins retirement after callback exit.
// Each Poll performs at most one drain round and leaves idle backoff to the
// caller. Return held resources or wake drivers between polls. Terminal
// release counts as progress, and the next Poll returns [ErrClosed].
// Before Start it returns [ErrNotStarted], including calls from callbacks.
func (r *Runtime) Poll() error {
	if r.ctx == nil {
		return ErrNotStarted
	}
	return r.poll()
}

// Stop retires runtime-owned operations and resources, then stops the ring.
// It must be called from the same goroutine as Start and Poll. When called by a
// handler during Poll, Close, ListenFD, or RemoveTimer, retirement is deferred
// until the outer dispatch has finished its callbacks. A caller-driven Poll
// advances retirement one round at a time. A completed Stop is idempotent.
// If the bounded route drain reports ErrDrainTimeout, ownership is
// retained and a later Stop call retries the drain.
// Returning from Stop alone therefore does not establish terminal release.
//
// After terminal Stop completion the Runtime is permanently unusable. If Stop
// reports ErrDrainTimeout through HandleError, the Runtime remains owned and
// may only be advanced by a later Stop or Shutdown retry on the same goroutine.
// Errors from individual teardown stages are routed to HandleError rather than
// returned. Call [Runtime.Shutdown] when the caller needs an explicit result.
func (r *Runtime) Stop() {
	_ = r.Shutdown()
}

// Shutdown retires runtime-owned operations and resources, then stops the
// ring. It has the same ownership and goroutine requirements as [Runtime.Stop],
// but returns ErrDrainTimeout when live ownership remains and returns any ring
// stop error after terminal release. During Runtime dispatch, including native
// transport notifications and policy failure handlers, Shutdown records the stop
// request and returns ErrWouldBlock. After the callbacks finish, caller-driven
// Poll advances retirement without waiting. Keep polling or call Shutdown
// directly to run the bounded drain. Other outer dispatches run that drain
// before returning.
// Runtime closes sockets from successful accepts observed after the stop request
// without invoking connection handlers for them.
// A recursive Shutdown from a shutdown callback also returns ErrWouldBlock. An
// ErrDrainTimeout result requires a later Shutdown or Stop retry on the same
// goroutine. Live drivers must retire, and packet hosts must settle their
// requests and caller-held capabilities, before terminal shutdown.
func (r *Runtime) Shutdown() error {
	if r.stopComplete {
		return nil
	}
	if r.shutdownActive {
		return ErrWouldBlock
	}
	if r.dispatchActive {
		r.stopRequested = true
		return ErrWouldBlock
	}
	return r.shutdown(true)
}

func (r *Runtime) shutdown(wait bool) error {
	r.stopRequested = false
	r.pollDraining = !wait
	r.shutdownActive = true
	defer func() {
		r.shutdownActive = false
		if r.opts.Policy != nil {
			r.opts.Policy.policyState().finish()
		}
	}()

	ctx := r.runtimeContext()
	begin := !r.stopped
	if begin {
		r.stopped = true
		for _, p := range r.datagrams {
			p.Close()
		}
		r.stopDrivers()
		r.beginAllTimerCloses(ctx)
		r.closeOpenConnections(ctx)
	}
	if begin || wait {
		r.closeListeners(ctx)
		r.progressClosingTimers(ctx)
		r.closeOpenConnections(ctx)
	}

	pending := r.hasDrainWork()
	var idle runtimeWait
	var deadline time.Time
	if wait && pending {
		deadline = time.Now().Add(stopDrainTimeout)
	}
	for {
		progress := begin
		if pending {
			if wait && !time.Now().Before(deadline) {
				break
			}
			advanced, err := r.drainStep(ctx)
			if err != nil {
				r.handler.HandleError(ctx, err)
				if !wait {
					return err
				}
				break
			}
			progress = progress || advanced
			pending = r.hasDrainWork()
		}
		if !pending {
			// The final target may have made a descriptor or resident releasable.
			r.closeListeners(ctx)
			r.progressClosingTimers(ctx)
			r.closeOpenConnections(ctx)
			if r.opts.Policy != nil {
				r.opts.Policy.policyState().finish()
			}
			if r.shutdownReady() {
				return r.finishShutdown(ctx)
			}
		}
		if !wait {
			if progress {
				return nil
			}
			return ErrWouldBlock
		}
		if !pending {
			break
		}
		begin = false
		if progress {
			idle.reset()
		} else {
			idle.waitUntil(r.driverDeadline(deadline))
		}
	}
	r.handler.HandleError(ctx, ErrDrainTimeout)
	return ErrDrainTimeout
}

func (r *Runtime) finishShutdown(ctx context.Context) error {
	r.handler.HandleStop(ctx)
	if r.timers != nil {
		r.timers.closeAll()
	}
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	var stopErr error
	if r.ring != nil {
		stopErr = r.ring.Stop()
		if stopErr != nil {
			r.handler.HandleError(ctx, stopErr)
		}
	}
	r.stopComplete = true
	r.pollDraining = false
	return stopErr
}

func (r *Runtime) shutdownReady() bool {
	if len(r.drivers) != 0 || !r.datagramsRetired() {
		return false
	}
	if r.opts.Policy != nil && r.opts.Policy.policyState().residents != 0 {
		return false
	}
	timers := 0
	if r.timers != nil {
		timers = len(r.timers.timers)
	}
	pooledReads := 0
	if r.readPool != nil {
		pooledReads = len(r.readPool.inFlight)
	}
	return r.routes.Len() == 0 &&
		len(r.connBufs) == 0 &&
		len(r.closing) == 0 &&
		len(r.sends) == 0 &&
		len(r.listeners) == 0 &&
		len(r.pendingConns) == 0 &&
		len(r.pendingConnectAddrs) == 0 &&
		len(r.pendingConnectRetry) == 0 &&
		r.pending[rawSend].count == 0 &&
		r.pending[rawRecv].count == 0 &&
		len(r.pendingAccept) == 0 &&
		len(r.pendingTimer) == 0 &&
		len(r.retiringTimers) == 0 &&
		timers == 0 &&
		pooledReads == 0
}

// runtimeWait gives nearby completions a bounded pause phase before sleeping.
// At the first scheduler-yield boundary, external readiness backoff takes over
// until progress resets both stages.
type runtimeWait struct {
	spin    spin.Wait
	backoff iox.Backoff
}

func (w *runtimeWait) wait() {
	w.waitUntil(time.Time{})
}

func (w *runtimeWait) waitUntil(deadline time.Time) {
	if !w.spin.WillYield() {
		w.spin.Once()
		return
	}
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		nominal := w.backoff.Duration()
		// Backoff caps before its ±12.5% jitter. Use its progression only
		// when even the positive jitter fits the observed sleep budget.
		if nominal+nominal/8 > remaining {
			time.Sleep(remaining)
			return
		}
	}
	w.backoff.Wait()
}

func (w *runtimeWait) reset() {
	w.spin.Reset()
	w.backoff.Reset()
}

// Run is a convenience wrapper that calls Start, polls in a loop until
// the context is canceled or an error occurs, then calls Shutdown. It
// uses a bounded spin.Wait pause phase for idle ErrWouldBlock batches, then
// sleeps with iox.Backoff until progress resets both stages. Sleep requests
// are bounded by the context deadline, shortest registered timer period,
// policy budget and driver deadlines. A shorter bounded sleep leaves
// Backoff's progression unchanged.
// Scheduler delay is outside this polling budget; it is not a timer-delivery
// guarantee. Run blocks until the event loop exits. Caller-driven Poll does
// not apply this wait policy.
//
// When the loop observes context cancellation, Run returns the context error
// if shutdown succeeds. If shutdown also fails, the result wraps both errors.
func (r *Runtime) Run(ctx context.Context) error {
	if err := r.Start(ctx); err != nil {
		return err
	}
	if r.opts.Policy != nil || len(r.drivers) > 0 || len(r.datagrams) > 0 {
		// Cold activation on the owning goroutine provisions Go's sleep timer
		// before the first policy wait. Subsequent sleeps reuse that timer.
		time.Sleep(time.Nanosecond)
	}
	var wait runtimeWait
	for !r.isStopping() {
		select {
		case <-r.ctx.Done():
			return joinRuntimeErrors(r.ctx.Err(), r.Shutdown())
		default:
		}
		if err := r.poll(); err != nil {
			if errors.Is(err, ErrWouldBlock) {
				if r.idleWait != nil {
					r.idleWait(&wait)
				} else if wait.spin.WillYield() {
					wait.waitUntil(r.idleDeadline())
				} else {
					wait.wait()
				}
				continue
			}
			return joinRuntimeErrors(err, r.Shutdown())
		}
		wait.reset()
	}
	return r.Shutdown()
}

// idleDeadline limits parking to one timer period, not to a guessed timerfd
// expiration. The kernel remains the authority for timer completion.
func (r *Runtime) idleDeadline() time.Time {
	deadline, _ := r.ctx.Deadline()
	var period time.Duration
	if r.timers != nil {
		for _, entry := range r.timers.timers {
			if entry.interval > 0 && (period == 0 || entry.interval < period) {
				period = entry.interval
			}
		}
	}
	if period > 0 {
		timerBudget := time.Now().Add(period)
		if deadline.IsZero() || timerBudget.Before(deadline) {
			deadline = timerBudget
		}
	}
	if r.opts.Policy != nil {
		p := r.opts.Policy.policyState()
		bound := time.Now().Add(p.idleCeiling)
		if due := p.nextDeadline(); !due.IsZero() && due.Before(bound) {
			bound = due
		}
		if deadline.IsZero() || bound.Before(deadline) {
			deadline = bound
		}
	}
	return r.driverDeadline(deadline)
}

func joinRuntimeErrors(primary, shutdown error) error {
	if primary == nil {
		return shutdown
	}
	if shutdown == nil {
		return primary
	}
	return errors.Join(primary, shutdown)
}

func (r *Runtime) runtimeContext() context.Context {
	if r.ctx != nil {
		return r.ctx
	}
	return context.Background()
}

func (r *Runtime) isStopping() bool {
	return r.stopRequested || r.stopped
}

func (r *Runtime) beginClose(conn Conn) bool {
	if _, ok := r.closing[conn]; ok {
		return false
	}
	if _, ok := r.connBufs[conn]; !ok {
		return false
	}
	state := r.sends[conn]
	if state != nil && state.endpoint.owner != nil {
		state.endpoint.owner.stop(state.endpoint)
	}
	delete(r.connBufs, conn)
	delete(r.pendingConns, conn)
	delete(r.pendingConnectAddrs, conn)
	delete(r.pendingConnectRetry, conn)
	if r.readPool != nil && !state.isReading() {
		r.readPool.Release(conn)
	}
	if state != nil {
		for dir, waiting := range state.waiting {
			if waiting {
				r.removeRaw(rawDirection(dir), conn, state)
			}
		}
		// End synchronous borrows before any close notification can reenter.
		state.retired = true
		state.discardQueued()
	}
	r.closing[conn] = struct{}{}
	if r.opts.Framed != nil {
		r.opts.Framed.stop(&r.opts.Framed.conns[state.endpoint.slot])
	}
	for _, finalizer := range r.connFinalizers {
		finalizer.FinalizeConn(conn)
	}
	return true
}

func (r *Runtime) submitClose(ctx context.Context, conn Conn) error {
	if r.closeStarter != nil {
		return r.closeStarter(conn)
	}
	admission := r.sends[conn]
	errno := zcall.Close(uintptr(int32(conn)))
	delete(r.closing, conn)
	delete(r.sends, conn)
	if r.readPool != nil {
		r.readPool.Release(conn)
	}
	r.handler.HandleClose(ctx, int32(conn))
	for _, finalizer := range r.closeFinalizers {
		finalizer.finalizeClose(conn, admission)
	}
	if r.opts.Framed != nil && admission != nil {
		r.opts.Framed.settled(&r.opts.Framed.conns[admission.endpoint.slot])
	}
	if admission != nil && admission.endpoint.owner != nil {
		admission.endpoint.owner.settle(admission.endpoint)
	}
	if errno != 0 && errno != uintptr(zcall.EBADF) {
		return zcall.Errno(errno)
	}
	return nil
}

func (r *Runtime) progressConnClose(ctx context.Context, conn Conn) (bool, error) {
	if !r.isClosing(conn) {
		return false, nil
	}

	var hasTargets, progress bool
	var firstErr error
	r.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
		if r.opts.Framed != nil && route.kind == runtimeRouteCancel && route.fd == int32(conn) {
			hasTargets = true
			return true
		}
		if !isConnTargetRoute(route, conn) {
			return true
		}
		hasTargets = true
		submitted, err := r.requestCancel(tok, route)
		progress = progress || submitted
		if err != nil && !errors.Is(err, ErrWouldBlock) && firstErr == nil {
			firstErr = err
		}
		return true
	})
	if hasTargets {
		return progress, firstErr
	}
	return true, r.submitClose(ctx, conn)
}

// requestCancel reports whether this call submitted a new cancel.
func (r *Runtime) requestCancel(tok takt.Token, target runtimeCompletionRoute) (bool, error) {
	if target.cancelPeer != 0 {
		return false, nil
	}
	var (
		cancelTok takt.Token
		err       error
	)
	if r.cancelStarter != nil {
		cancelTok, err = r.cancelStarter(tok)
	} else {
		cancelTok, err = r.submitCancel(tok)
	}
	if err != nil {
		return false, err
	}
	target.cancelPeer = cancelTok
	r.routes.Store(tok, target)
	r.routes.Store(cancelTok, runtimeCompletionRoute{kind: runtimeRouteCancel, fd: target.fd, cancelPeer: tok})
	return true, nil
}

// One cancellation can always obtain a context, even with every ordinary
// context in use. Further cancellations can use the pool concurrently.
func (r *Runtime) submitCancel(target takt.Token) (takt.Token, error) {
	return submitReserved(r, &r.cancelSQE, CancelOp{Target: target})
}

// Spend the matching private context first. A busy one leaves the pool
// available for concurrent posts. SQ pressure applies to both sources.
func submitReserved[C submissionContext, O backendOp[C]](r *Runtime, ext *uring.ExtSQE, op O) (takt.Token, error) {
	if loadToken(ext) != 0 {
		return submitBackendOpConcrete(r.backend, op)
	}
	ctx := uring.PackExtended(ext)
	if err := op.submit(r.ring, C(ctx)); err != nil {
		*ext = uring.ExtSQE{}
		return 0, err
	}
	tok := tokenFromContext(ctx)
	storeToken(ext, tok)
	return tok, nil
}

func (r *Runtime) progressClosingConns(ctx context.Context) bool {
	progress := false
	for conn := range r.closing {
		advanced, err := r.progressConnClose(ctx, conn)
		progress = progress || advanced
		if err != nil {
			r.handler.HandleError(ctx, err)
		}
	}
	return progress
}

func isConnTargetRoute(route runtimeCompletionRoute, conn Conn) bool {
	if route.fd != int32(conn) {
		return false
	}
	switch route.kind {
	case runtimeRouteRecv, runtimeRouteSend, runtimeRouteConnect:
		return true
	default:
		return false
	}
}

func (r *Runtime) isClosing(conn Conn) bool {
	_, ok := r.closing[conn]
	return ok
}

func (r *Runtime) beginTimerClose(ctx context.Context, id int) bool {
	if r.timers == nil {
		return false
	}
	entry, ok := r.timers.timers[id]
	if !ok {
		return false
	}
	if r.retiringTimers == nil {
		r.retiringTimers = make(map[int]struct{})
	}
	if _, ok := r.retiringTimers[id]; ok {
		return false
	}
	r.retiringTimers[id] = struct{}{}
	delete(r.pendingTimer, id)
	if entry.fd != nil {
		if err := entry.fd.Disarm(); err != nil {
			r.handler.HandleError(ctx, err)
		}
	}
	return true
}

func (r *Runtime) beginAllTimerCloses(ctx context.Context) {
	if r.timers == nil {
		return
	}
	for id := range r.timers.timers {
		r.beginTimerClose(ctx, id)
	}
}

func (r *Runtime) progressTimerClose(id int) (bool, error) {
	if !r.isTimerRetiring(id) || r.timers == nil {
		return false, nil
	}
	entry := r.timers.timers[id]
	if entry == nil {
		delete(r.retiringTimers, id)
		return true, nil
	}

	fd := int32(-1)
	if entry.fd != nil {
		fd = entry.fd.Raw()
	}
	var hasTargets, progress bool
	var firstErr error
	r.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
		if route.kind != runtimeRouteTimerRead || route.fd != fd {
			return true
		}
		hasTargets = true
		submitted, err := r.requestCancel(tok, route)
		progress = progress || submitted
		if err != nil && !errors.Is(err, ErrWouldBlock) && firstErr == nil {
			firstErr = err
		}
		return true
	})
	if hasTargets {
		return progress, firstErr
	}

	var closeErr error
	if entry.fd != nil {
		closeErr = entry.fd.Close()
	}
	delete(r.timers.timers, id)
	delete(r.retiringTimers, id)
	return true, closeErr
}

func (r *Runtime) progressClosingTimers(ctx context.Context) bool {
	progress := false
	for id := range r.retiringTimers {
		advanced, err := r.progressTimerClose(id)
		progress = progress || advanced
		if err != nil {
			r.handler.HandleError(ctx, err)
		}
	}
	return progress
}

func (r *Runtime) isTimerRetiring(id int) bool {
	_, ok := r.retiringTimers[id]
	return ok
}

func (r *Runtime) closeListeners(ctx context.Context) {
	for listener := range r.listeners {
		delete(r.pendingAccept, listener)
		hasTargets := false
		r.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
			if route.kind != runtimeRouteAccept || route.fd != int32(listener) {
				return true
			}
			hasTargets = true
			if _, err := r.requestCancel(tok, route); err != nil && !errors.Is(err, ErrWouldBlock) {
				r.handler.HandleError(ctx, err)
			}
			return true
		})
		if hasTargets {
			continue
		}
		errno := zcall.Close(uintptr(int32(listener)))
		if errno != 0 && errno != uintptr(zcall.EBADF) {
			r.handler.HandleError(ctx, zcall.Errno(errno))
		}
		delete(r.listeners, listener)
	}
}

func (r *Runtime) hasDrainWork() bool {
	return r.routes.Len() != 0 || len(r.drivers) != 0 || !r.datagramsRetired()
}

func (r *Runtime) drainStep(ctx context.Context) (bool, error) {
	progress, err := r.submitDrainCancels()
	if err != nil {
		return progress, err
	}
	n, err := r.backend.pollExtended(len(r.backend.cqes))
	if err != nil {
		return progress, err
	}
	if n > 0 {
		for i := range n {
			r.handleExtCQE(ctx, &r.backend.cqes[i])
		}
		r.closeListeners(ctx)
		r.progressClosingTimers(ctx)
		r.progressClosingConns(ctx)
		progress = true
	}
	if r.pumpDatagrams() {
		progress = true
	}
	if len(r.drivers) != 0 && r.stepDrivers(time.Now()) {
		progress = true
	}
	return progress, nil
}

func (r *Runtime) submitDrainCancels() (bool, error) {
	var progress bool
	var firstErr error
	r.routes.ForEach(func(tok takt.Token, route runtimeCompletionRoute) bool {
		if route.kind == runtimeRouteCancel {
			return true
		}
		submitted, err := r.requestCancel(tok, route)
		progress = progress || submitted
		if err != nil && !errors.Is(err, ErrWouldBlock) {
			firstErr = err
			return false
		}
		return true
	})
	return progress, firstErr
}

func (r *Runtime) closeOpenConnections(ctx context.Context) {
	for conn := range r.connBufs {
		if !r.beginClose(conn) {
			continue
		}
		r.notifyDisconnect(ctx, conn)
	}
	r.progressClosingConns(ctx)
}

func (r *Runtime) notifyDisconnect(ctx context.Context, conn Conn) {
	r.handler.HandleDisconnect(ctx, conn)
	for _, finalizer := range r.disconnectFinalizers {
		finalizer.finalizeDisconnect(conn)
	}
}

// --- Internal dispatch ---
//
// Internal methods trust their callers: no redundant nil checks, no
// parameter validation. The event loop hot path (poll → handleCQE →
// on* → startRecv) is kept as tight as possible.

func (r *Runtime) poll() error {
	if r.dispatchActive || r.shutdownActive {
		return ErrWouldBlock
	}
	if r.isStopping() {
		if r.pollDraining {
			return r.shutdown(false)
		}
		return ErrClosed
	}
	r.dispatchActive = true
	ctx := r.ctx
	progress := r.progressClosingConns(ctx)
	if r.stopRequested {
		return r.finishPoll(nil)
	}
	if r.progressClosingTimers(ctx) {
		progress = true
	}
	if r.stopRequested {
		return r.finishPoll(nil)
	}
	if r.opts.Policy == nil && r.flushPendingWork(ctx) {
		progress = true
	}
	if r.stopRequested {
		return r.finishPoll(nil)
	}
	n, err := r.backend.pollExtended(len(r.backend.cqes))
	if err != nil {
		return r.finishPoll(err)
	}
	if r.opts.Policy != nil {
		now := time.Now()
		for i := range n {
			cqe := &r.backend.cqes[i]
			if cqe.Ext == nil || cqe.Res <= 0 {
				continue
			}
			route, ok := r.routes.Load(loadToken(cqe.Ext))
			if !ok || route.kind != runtimeRouteRecv && route.kind != runtimeRouteSend {
				continue
			}
			if state := r.sends[Conn(route.fd)]; state != nil {
				r.opts.Policy.progress(state.endpoint, now)
			}
		}
		if r.opts.Policy.policyState().expire(now) {
			progress = true
		}
	}

	for i := range n {
		r.handleExtCQE(ctx, &r.backend.cqes[i])
	}
	if r.opts.Policy != nil && !r.stopRequested && r.flushPendingWork(ctx) {
		progress = true
	}
	if r.opts.Framed != nil && !r.stopRequested && r.opts.Framed.pump(ctx) {
		progress = true
	}
	if !r.stopRequested && r.pumpDatagrams() {
		progress = true
	}
	if !r.stopRequested && len(r.drivers) > 0 && r.stepDrivers(time.Now()) {
		progress = true
	}
	if n == 0 && !progress {
		return r.finishPoll(ErrWouldBlock)
	}
	return r.finishPoll(nil)
}

func (r *Runtime) finishDispatch(dispatchErr error) error {
	return r.endDispatch(dispatchErr, true)
}

func (r *Runtime) finishPoll(dispatchErr error) error {
	return r.endDispatch(dispatchErr, false)
}

func (r *Runtime) endDispatch(dispatchErr error, wait bool) error {
	r.dispatchActive = false
	if r.opts.Policy != nil {
		r.opts.Policy.policyState().finish()
	}
	if r.stopRequested {
		if !wait && dispatchErr == ErrWouldBlock {
			dispatchErr = nil // accepting the stop advanced this poll
		}
		return joinRuntimeErrors(dispatchErr, r.shutdown(wait))
	}
	return dispatchErr
}

// Deferred posts share SQ space and ordinary request contexts. Only
// queued sends can also use a private context, so try them first. Once
// a post would block, leave the rest pending until the next pass.
func (r *Runtime) flushPendingWork(ctx context.Context) bool {
	if r.isStopping() {
		return false
	}
	progress := false
	if r.pending[rawSend].count != 0 {
		advanced, refused := r.flushRaw(ctx, rawSend)
		if refused || r.isStopping() {
			return advanced
		}
		progress = advanced
	}
	if len(r.pendingConnectRetry) != 0 {
		for conn := range r.pendingConnectRetry {
			var err error
			_, open := r.connBufs[conn]
			_, pending := r.pendingConns[conn]
			if open && pending && !r.isClosing(conn) {
				err = r.submitConnect(conn)
				if err != nil && errors.Is(err, ErrWouldBlock) {
					return progress
				}
			}
			delete(r.pendingConnectRetry, conn)
			progress = true
			if err != nil {
				r.failConnect(ctx, conn, err)
				if r.isStopping() {
					return true
				}
			}
		}
	}
	// A terminal callback may have queued another write.
	if r.pending[rawRecv].count != 0 && r.pending[rawSend].count == 0 {
		advanced, refused := r.flushRaw(ctx, rawRecv)
		progress = progress || advanced
		if refused || r.isStopping() {
			return progress
		}
	}
	if len(r.pendingAccept) != 0 {
		for listener := range r.pendingAccept {
			var err error
			if _, live := r.listeners[listener]; live {
				err = r.startAccept(listener)
				if err != nil && errors.Is(err, ErrWouldBlock) {
					return progress
				}
			}
			delete(r.pendingAccept, listener)
			progress = true
			if err != nil {
				r.handleAcceptArmError(ctx, listener, err)
				if r.isStopping() {
					return true
				}
			}
		}
	}
	if len(r.pendingTimer) != 0 && r.timers != nil {
		for id := range r.pendingTimer {
			var err error
			entry := r.timers.timers[id]
			if entry != nil {
				err = r.submitTimerRead(entry)
				if err != nil && errors.Is(err, ErrWouldBlock) {
					return progress
				}
			}
			delete(r.pendingTimer, id)
			progress = true
			if err != nil {
				r.handleTimerReadArmError(ctx, entry, err)
				if r.isStopping() {
					return true
				}
			}
		}
	}
	return progress
}

// A silent read can keep its context indefinitely. Give waiting writes
// first use of returned contexts, then let reads take any spare capacity.
// Each direction stops at the first shared refusal or terminal callback.
func (r *Runtime) flushRaw(ctx context.Context, dir rawDirection) (progress, refused bool) {
	q := &r.pending[dir]
	for q.count != 0 {
		conn := q.first
		state := r.sends[conn]
		var err error
		if dir == rawSend {
			err = r.submitSend(conn, state)
		} else if err = r.policyEligibility(conn); err == nil {
			err = r.submitRecv(conn, state)
		}
		if err != nil && errors.Is(err, ErrWouldBlock) {
			return progress, true
		}
		// Expiry and error callbacks can close and reuse this descriptor.
		r.removeRaw(dir, conn, state)
		progress = true
		if err != nil {
			if dir == rawSend {
				r.failSend(ctx, conn, err)
			} else if !r.stopExpiredEndpoint(conn, err) {
				r.finishConnIO(ctx, conn, state, err)
			}
			break
		}
	}
	return progress, false
}

func (r *Runtime) handleExtCQE(ctx context.Context, cqe *uring.ExtCQE) {
	if cqe == nil || cqe.Ext == nil {
		return
	}

	tok := loadToken(cqe.Ext)
	if r.packetRoutes != nil {
		if route, ok := r.packetRoutes.Load(tok); ok {
			r.packetRoutes.Delete(tok)
			// Settle this identity before callbacks can submit a new target/cancel.
			route.owner.recycle(route.kind, cqe)
			route.owner.complete(route.kind, cqe)
			return
		}
	}
	route, ok := r.routes.Load(tok)
	if !ok {
		r.recycleCompletionExt(cqe)
		return
	}
	view := &uring.CQEView{Res: cqe.Res, Flags: cqe.Flags}
	if route.kind != runtimeRouteAccept || !view.HasMore() {
		r.routes.Delete(tok)
		r.settleCompletion(tok, route, cqe)
	}
	if r.opts.Framed != nil {
		if state := r.sends[Conn(route.fd)]; state != nil {
			if isConnTargetRoute(route, Conn(route.fd)) {
				state.endpoint.owner.observe(state.endpoint, TargetObservation, 1)
			} else if route.kind == runtimeRouteCancel {
				state.endpoint.owner.observe(state.endpoint, CancelObservation, 1)
			}
		}
	}

	switch route.kind {
	case runtimeRouteAccept:
		r.onAccept(ctx, view, route.fd)
	case runtimeRouteRecv:
		r.onRecv(ctx, view, route.fd)
	case runtimeRouteSend:
		r.onSend(ctx, view, route.fd)
	case runtimeRouteConnect:
		r.onConnect(ctx, view, route.fd)
	case runtimeRouteTimerRead:
		r.onTimerRead(ctx, view, route.fd)
	case runtimeRouteCancel:
	}
	switch {
	case isConnTargetRoute(route, Conn(route.fd)) && r.isClosing(Conn(route.fd)):
		if _, err := r.progressConnClose(ctx, Conn(route.fd)); err != nil {
			r.handler.HandleError(ctx, err)
		}
	case route.kind == runtimeRouteTimerRead && r.timers != nil:
		if entry := r.timers.findByFD(route.fd); entry != nil && r.isTimerRetiring(entry.id) {
			if _, err := r.progressTimerClose(entry.id); err != nil {
				r.handler.HandleError(ctx, err)
			}
		}
	case route.kind == runtimeRouteAccept && r.isStopping():
		r.closeListeners(ctx)
	}
}

// Settle the terminal identity before a callback can submit new work. A live
// reciprocal cancel retains its target until the cancel itself completes.
func (r *Runtime) settleCompletion(tok takt.Token, route runtimeCompletionRoute, cqe *uring.ExtCQE) {
	if route.kind == runtimeRouteCancel {
		r.settleCancel(cqe, route.retiredTarget)
		return
	}
	if route.cancelPeer != 0 && !cqe.HasMore() {
		// If the cancel finished first, its token may already name another request.
		control, live := r.routes.Load(route.cancelPeer)
		if live && control.kind == runtimeRouteCancel && control.cancelPeer == tok {
			control.retiredTarget = cqe.Ext
			r.routes.Store(route.cancelPeer, control)
			return
		}
	}
	r.recycleCompletionExt(cqe)
}

// A terminal cancellation releases the target it still names and returns
// its own identity to the allocator that supplied it.
func (r *Runtime) settleCancel(cqe *uring.ExtCQE, retiredTarget *uring.ExtSQE) {
	if retiredTarget != nil {
		r.recycleCompletionExt(&uring.ExtCQE{Ext: retiredTarget})
	}
	if cqe.Ext == &r.cancelSQE {
		r.cancelSQE = uring.ExtSQE{}
		return
	}
	r.recycleCompletionExt(cqe)
}

func (r *Runtime) rememberRoute(tok takt.Token, kind runtimeRouteKind, fd int32) {
	if r.routes == nil {
		r.routes = newTokenRouteTable[runtimeCompletionRoute]()
	}
	route := runtimeCompletionRoute{kind: kind, fd: fd}
	if kind == runtimeRouteRecv {
		if buf := r.connBufs[Conn(fd)]; len(buf) > 0 {
			route.readBuffer = &buf[0]
		}
	}
	r.routes.Store(tok, route)
}

func (r *Runtime) recycleCompletionExt(cqe *uring.ExtCQE) {
	if cqe == nil || cqe.Ext == nil || cqe.HasMore() || r.ring == nil {
		return
	}
	// A target held by a live cancel also returns through this path.
	if cqe.Ext == &r.writeSQE {
		*cqe.Ext = uring.ExtSQE{}
		return
	}
	r.ring.PutExtSQE(cqe.Ext)
}

func runtimeCQEError(cqe *uring.CQEView) error {
	if cqe == nil || cqe.Res >= 0 {
		return nil
	}
	errno := zcall.Errno(-cqe.Res)
	if errno == zcall.EAGAIN {
		return ErrWouldBlock
	}
	return errno
}

func (r *Runtime) onAccept(ctx context.Context, cqe *uring.CQEView, listenerFD int32) {
	listener := Listener(listenerFD)
	if err := runtimeCQEError(cqe); err != nil {
		if r.isStopping() && errors.Is(err, zcall.Errno(zcall.ECANCELED)) {
			return
		}
		if errors.Is(err, ErrWouldBlock) {
			if !cqe.HasMore() && !r.isStopping() {
				r.handleAcceptArmError(ctx, listener, err)
			}
			return
		}
		r.handler.HandleError(ctx, err)
		if !cqe.HasMore() && !r.isStopping() {
			r.rearmAccept(ctx, listener)
		}
		return
	}
	conn := Conn(cqe.Res)
	if r.isStopping() {
		// This accept owns a new descriptor even while the listener is retiring.
		zcall.Close(uintptr(int32(conn)))
		return
	}
	var endpoint Endpoint
	if r.opts.Policy != nil {
		var err error
		endpoint, err = r.opts.Policy.admit(Admission{Conn: conn, Listener: listener})
		if err != nil {
			// No target references this newly accepted descriptor. Rejection
			// needs neither ordinary quota nor an SQ entry to close it.
			zcall.Close(uintptr(int32(conn)))
			r.handler.HandleError(ctx, err)
			if !cqe.HasMore() && !r.isStopping() {
				r.rearmAccept(ctx, listener)
			}
			return
		}
	}
	if err := r.openEndpoint(conn, endpoint); err != nil {
		zcall.Close(uintptr(int32(conn)))
		if endpoint.owner != nil {
			endpoint.owner.rollback(endpoint)
		}
		// The ordinary input reservation reports expiry before returning.
		if err != ErrDeadline {
			r.handler.HandleError(ctx, err)
		}
		if !cqe.HasMore() && !r.isStopping() {
			r.rearmAccept(ctx, listener)
		}
		return
	}
	state := r.sends[conn]
	r.handler.HandleAccept(ctx, conn, listener)
	if !cqe.HasMore() && !r.isStopping() {
		r.rearmAccept(ctx, listener)
	}
	if _, ok := r.connBufs[conn]; !ok || r.sends[conn] != state {
		return // handler closed the connection
	}
	if r.isStopping() {
		r.Close(conn)
		return
	}
	if err := r.activateStream(conn); err != nil {
		r.handleRecvArmError(ctx, conn, err)
		return
	}
	if err := r.startRecv(conn, state); err != nil {
		r.handleRecvArmError(ctx, conn, err)
		return
	}
}

func (r *Runtime) onRecv(ctx context.Context, cqe *uring.CQEView, fd int32) {
	conn := Conn(fd)
	// Admission identity survives callbacks that close and reuse the same fd.
	state := r.sends[conn]
	if f := r.opts.Framed; f != nil && state != nil {
		f.inputComplete(&f.conns[state.endpoint.slot], max(0, int(cqe.Res)))
	} else if state != nil {
		state.receiving = inputIdle
	}
	if _, ok := r.connBufs[conn]; !ok {
		if r.readPool != nil {
			r.readPool.Release(conn)
		}
		return
	}
	if r.isClosing(conn) {
		if r.readPool != nil {
			r.readPool.Release(conn)
		}
		return
	}
	if r.opts.Framed != nil {
		r.opts.Framed.receive(ctx, &r.opts.Framed.conns[state.endpoint.slot], cqe)
		return
	}
	if cqe.Res > 0 {
		if r.opts.Policy != nil {
			if err := r.opts.Policy.check(state.endpoint, DeliveryFrontier, time.Now()); err != nil {
				r.opts.Policy.policyState().abort(state.endpoint, err)
				return
			}
		}
		r.handler.HandleData(ctx, conn, r.connBufs[conn][:cqe.Res:cqe.Res])
		if _, ok := r.connBufs[conn]; !ok || r.sends[conn] != state {
			// Closing in HandleData can release the read slot immediately.
			// Never rearm a replacement admission on the same descriptor.
			return
		}
		if r.isStopping() {
			return
		}
		if err := r.startRecv(conn, state); err != nil {
			r.handleRecvArmError(ctx, conn, err)
		}
		return
	}
	err := runtimeCQEError(cqe)
	if errors.Is(err, ErrWouldBlock) {
		r.handleRecvArmError(ctx, conn, err)
		return
	}
	r.finishConnIO(ctx, conn, state, err)
}

func (r *Runtime) onSend(ctx context.Context, cqe *uring.CQEView, fd int32) {
	conn := Conn(fd)
	state := r.sends[conn]
	if r.opts.Framed != nil && state != nil {
		r.opts.Framed.written(&r.opts.Framed.conns[state.endpoint.slot], cqe)
		return
	}
	if state == nil || state.items == 0 {
		if err := runtimeCQEError(cqe); err != nil && !r.isClosing(conn) {
			if !errors.Is(err, ErrWouldBlock) {
				r.handler.HandleError(ctx, err)
			}
		}
		return
	}

	if err := runtimeCQEError(cqe); err != nil {
		if errors.Is(err, ErrWouldBlock) {
			if r.isClosing(conn) {
				return
			}
			// Even EAGAIN consumed a submission turn.
			r.queueRaw(rawSend, conn, state)
			return
		}
		r.failSend(ctx, conn, err)
		return
	}
	if r.isClosing(conn) {
		// submitClose needs this admission identity to retire close waiters.
		return
	}
	if cqe.Res == 0 {
		r.failSend(ctx, conn, nil)
		return
	}
	if state.advance(int(cqe.Res)) {
		completed := state.finishCurrent()
		written := completed.size
		hasNext := state.items != 0
		if completed.handler == nil {
			r.handler.HandleWritten(ctx, conn, written)
		} else {
			r.deliverEffectWrite(ctx, conn, effectWrite{
				handler: completed.handler, receipt: completed.receipt,
				admission: state, written: written,
			})
		}
		// If the queue emptied, a reentrant Send owns its own first attempt.
		if !hasNext || r.isClosing(conn) || r.sends[conn] != state {
			return
		}
	}
	if r.isStopping() {
		return
	}
	// A suffix and a queued successor both need another turn.
	if err := r.submitSend(conn, state); err != nil {
		if errors.Is(err, ErrWouldBlock) {
			r.queueRaw(rawSend, conn, state)
			return
		}
		r.failSend(ctx, conn, err)
	}
}

func (r *Runtime) failSend(ctx context.Context, conn Conn, err error) {
	if r.isClosing(conn) || r.stopExpiredEndpoint(conn, err) {
		return
	}
	state := r.sends[conn]
	if _, open := r.connBufs[conn]; open {
		if state != nil {
			state.reset()
		}
	} else {
		delete(r.sends, conn)
	}
	r.finishConnIO(ctx, conn, state, err)
}

// openConn provisions all send storage before exposing the connection to a
// handler. Idle connections retain this bounded storage until retirement.
func (r *Runtime) openConn(conn Conn) {
	maxItems, maxBytes := r.opts.MaxPendingSends, r.opts.MaxPendingSendBytes
	if maxItems < 1 {
		maxItems = DefaultMaxPendingSends
	}
	if maxBytes < 1 {
		maxBytes = DefaultMaxPendingSendBytes
	}
	if r.sends == nil {
		r.sends = make(map[Conn]*connSendState)
	}
	r.sends[conn] = newConnSendState(maxItems, maxBytes)
	r.connBufs[conn] = nil
}

func (r *Runtime) attachEndpoint(conn Conn, endpoint Endpoint) {
	if endpoint.owner == nil {
		return
	}
	r.sends[conn].endpoint = endpoint
	endpoint.owner.slots[endpoint.slot].admission.Conn = conn
}

func (r *Runtime) onConnect(ctx context.Context, cqe *uring.CQEView, fd int32) {
	conn := Conn(fd)
	if r.isClosing(conn) {
		return
	}
	if err := runtimeCQEError(cqe); err != nil {
		if errors.Is(err, ErrWouldBlock) {
			if r.isStopping() {
				return
			}
			r.handleConnectWouldBlock(ctx, conn)
			return
		}
		r.failConnect(ctx, conn, err)
		return
	}
	delete(r.pendingConns, conn)
	delete(r.pendingConnectAddrs, conn)
	delete(r.pendingConnectRetry, conn)
	state := r.sends[conn]
	if r.opts.Policy != nil && r.opts.Policy.policyState().expired(state.endpoint, time.Now()) {
		r.opts.Policy.policyState().abort(state.endpoint, ErrDeadline)
		return
	}
	r.handler.HandleConnect(ctx, conn)
	if _, ok := r.connBufs[conn]; !ok || r.sends[conn] != state {
		return
	}
	if r.isStopping() {
		r.Close(conn)
		return
	}
	if err := r.activateStream(conn); err != nil {
		r.handleRecvArmError(ctx, conn, err)
		return
	}
	if err := r.startRecv(conn, state); err != nil {
		r.handleRecvArmError(ctx, conn, err)
		return
	}
}

func (r *Runtime) onTimerRead(ctx context.Context, cqe *uring.CQEView, fd int32) {
	entry := r.timers.findByFD(fd)
	if entry == nil {
		return
	}
	if r.isTimerRetiring(entry.id) {
		return
	}
	if err := runtimeCQEError(cqe); err != nil {
		if errors.Is(err, ErrWouldBlock) {
			r.handleTimerReadArmError(ctx, entry, err)
			return
		}
		r.handler.HandleError(ctx, err)
		r.RemoveTimer(entry.id)
		return
	}
	if r.isStopping() {
		r.RemoveTimer(entry.id)
		return
	}
	keep := r.handler.HandleTicked(ctx, entry.id, time.Now())
	if r.isStopping() {
		r.RemoveTimer(entry.id)
		return
	}
	if keep {
		if current, ok := r.timers.timers[entry.id]; !ok || current != entry {
			return
		}
		if err := r.submitTimerRead(entry); err != nil {
			r.handleTimerReadArmError(ctx, entry, err)
		}
	} else {
		r.RemoveTimer(entry.id)
	}
}

func (r *Runtime) handleConnectWouldBlock(ctx context.Context, conn Conn) {
	if _, ok := r.connBufs[conn]; !ok {
		return
	}
	if r.pendingConns == nil {
		r.pendingConns = make(map[Conn]struct{})
	}
	r.pendingConns[conn] = struct{}{}
	if err := r.submitConnect(conn); err != nil {
		if errors.Is(err, ErrWouldBlock) {
			if r.pendingConnectRetry == nil {
				r.pendingConnectRetry = make(map[Conn]struct{})
			}
			r.pendingConnectRetry[conn] = struct{}{}
			return
		}
		r.failConnect(ctx, conn, err)
		return
	}
	delete(r.pendingConnectRetry, conn)
}

func (r *Runtime) failConnect(ctx context.Context, conn Conn, err error) {
	state := r.sends[conn]
	delete(r.pendingConns, conn)
	delete(r.pendingConnectAddrs, conn)
	delete(r.pendingConnectRetry, conn)
	if r.stopExpiredEndpoint(conn, err) {
		return
	}
	r.finishConnIO(ctx, conn, state, err)
}

func (r *Runtime) handleRecvArmError(ctx context.Context, conn Conn, err error) {
	if err == ErrDeadline {
		// Both receive eligibility and input reservation report through abort.
		return
	}
	if errors.Is(err, ErrWouldBlock) {
		if r.opts.Framed != nil {
			return // The framed pump retries while the input direction is open.
		}
		r.queueRaw(rawRecv, conn, r.sends[conn])
		return
	}
	r.finishConnIO(ctx, conn, r.sends[conn], err)
}

func (r *Runtime) handleAcceptArmError(ctx context.Context, listener Listener, err error) {
	if errors.Is(err, ErrWouldBlock) {
		if r.pendingAccept == nil {
			r.pendingAccept = make(map[Listener]struct{})
		}
		r.pendingAccept[listener] = struct{}{}
		return
	}
	r.handler.HandleError(ctx, err)
	errno := zcall.Close(uintptr(int32(listener)))
	if errno != 0 && errno != uintptr(zcall.EBADF) {
		r.handler.HandleError(ctx, zcall.Errno(errno))
	}
	delete(r.listeners, listener)
}

func (r *Runtime) handleTimerReadArmError(ctx context.Context, entry *timerEntry, err error) {
	if errors.Is(err, ErrWouldBlock) {
		if r.pendingTimer == nil {
			r.pendingTimer = make(map[int]struct{})
		}
		r.pendingTimer[entry.id] = struct{}{}
		return
	}
	r.handler.HandleError(ctx, err)
	r.RemoveTimer(entry.id)
}

func (r *Runtime) startAccept(listener Listener) error {
	if r.acceptStarter != nil {
		return r.acceptStarter(listener)
	}
	tok, err := submitStreamOpConcrete(r.backend, AcceptMultiShotOp{ListenerFD: int32(listener)})
	if err != nil {
		return err
	}
	r.rememberRoute(tok, runtimeRouteAccept, int32(listener))
	return nil
}

func (r *Runtime) submitConnect(conn Conn) error {
	if err := r.policyEligibility(conn); err != nil {
		return err
	}
	if r.connectStarter != nil {
		return r.connectStarter(conn)
	}
	addr := r.pendingConnectAddrs[conn]
	if addr == nil {
		return ErrNotConnected
	}
	tok, err := submitBackendOpConcrete(r.backend, ConnectOp{
		FD:     int32(conn),
		Remote: addr,
	})
	if err != nil {
		return err
	}
	r.rememberRoute(tok, runtimeRouteConnect, int32(conn))
	return nil
}

// Receive admission publishes expiry before invoking the endpoint's error handler.
func (r *Runtime) checkRecv(conn Conn) error {
	err := r.policyEligibility(conn)
	if err == ErrDeadline {
		e := r.sends[conn].endpoint
		e.owner.abort(e, err)
	}
	return err
}

func (r *Runtime) startRecv(conn Conn, state *connSendState) error {
	if err := r.checkRecv(conn); err != nil {
		return err
	}
	if f := r.opts.Framed; f != nil {
		if state.isReading() {
			return nil
		}
		c := &f.conns[state.endpoint.slot]
		buf, err := f.inputBuffer(c)
		if err != nil {
			return err
		}
		r.connBufs[conn] = buf
	} else if r.pending[rawSend].count != 0 || r.pending[rawRecv].count != 0 {
		return ErrWouldBlock
	}
	return r.submitRecv(conn, state)
}

func (r *Runtime) submitRecv(conn Conn, state *connSendState) error {
	if r.recvStarter != nil {
		return r.recvStarter(conn)
	}
	buf := r.connBufs[conn]
	if buf == nil {
		if r.readPool != nil {
			if idx := r.readPool.Acquire(conn); idx >= 0 {
				buf = r.readPool.slots.Value(idx)
			}
		}
		if buf == nil {
			buf = make([]byte, r.opts.ReadBufferSize)
		}
		r.connBufs[conn] = buf
	}
	tok, err := submitBackendOpConcrete(r.backend, ReadOp{
		FD:  int32(conn),
		Buf: buf,
	})
	if err != nil {
		return err
	}
	r.rememberRoute(tok, runtimeRouteRecv, int32(conn))
	state.receiving = inputInFlight
	return nil
}

func (r *Runtime) submitTimerRead(entry *timerEntry) error {
	if r.timerReadStarter != nil {
		return r.timerReadStarter(entry)
	}
	tok, err := submitBackendOpConcrete(r.backend, ReadOp{
		FD:  entry.fd.Raw(),
		Buf: entry.buf[:],
	})
	if err != nil {
		return err
	}
	r.rememberRoute(tok, runtimeRouteTimerRead, entry.fd.Raw())
	return nil
}

// Release ordinary admission before reporting a terminal failure. The callback
// can close the original connection and admit another on the same descriptor.
func (r *Runtime) finishConnIO(ctx context.Context, conn Conn, state *connSendState, err error) {
	if err != nil {
		if state != nil && state.endpoint.owner != nil {
			e := state.endpoint
			if f := r.opts.Framed; f != nil {
				f.conns[e.slot].failInput(err)
			}
			e.owner.stop(e)
		}
		r.handler.HandleError(ctx, err)
	}
	if r.sends[conn] != state {
		return
	}
	if closeErr := r.disconnectConn(ctx, conn); closeErr != nil {
		r.handler.HandleError(ctx, closeErr)
	}
}

func (r *Runtime) disconnectConn(ctx context.Context, conn Conn) error {
	if !r.beginClose(conn) {
		return nil
	}
	r.notifyDisconnect(ctx, conn)
	_, err := r.progressConnClose(ctx, conn)
	return err
}

func (r *Runtime) submitSend(conn Conn, state *connSendState) error {
	if err := r.policyEligibility(conn); err != nil {
		return err
	}
	if state.items == 0 {
		return nil
	}
	if r.pending[rawSend].count != 0 && r.pending[rawSend].first != conn {
		return ErrWouldBlock
	}
	if r.sendStarter != nil {
		return r.sendStarter(conn)
	}
	op := SendOp{FD: int32(conn), Buf: state.remaining()}
	var tok takt.Token
	var err error
	// Silent reads can hold the entire pool before the first Send.
	// Only a queued head may use the owner's retry context.
	if state.waiting[rawSend] {
		tok, err = submitReserved(r, &r.writeSQE, op)
	} else {
		tok, err = submitBackendOpConcrete(r.backend, op)
	}
	if err != nil {
		return err
	}
	r.rememberRoute(tok, runtimeRouteSend, int32(conn))
	return nil
}

func (r *Runtime) rearmAccept(ctx context.Context, listener Listener) {
	if err := r.startAccept(listener); err != nil {
		r.handleAcceptArmError(ctx, listener, err)
	}
}

func (s *connSendState) isReading() bool {
	return s != nil && s.receiving == inputInFlight
}

// ListenAndServe is a convenience that creates a Runtime, listens on the
// given address, and drives [Runtime.Run] with ctx. If HandleListen requests
// shutdown, ListenAndServe returns the result of that shutdown attempt.
// If bounded shutdown leaves live ownership, it returns a [ShutdownError]
// carrying the Runtime so the caller can retry shutdown on the same goroutine.
func ListenAndServe(ctx context.Context, network, address string, handler Handler, opts ...RuntimeOptions) error {
	o := DefaultRuntimeOptions()
	if len(opts) > 0 {
		o = opts[0]
	}

	rt, err := NewRuntime(handler, o)
	if err != nil {
		return err
	}

	// Own the listener dispatch so a callback's deferred shutdown result
	// reaches the caller that owns the whole service lifecycle.
	rt.dispatchActive = true
	err = rt.Listen(network, address)
	if err != nil {
		rt.stopRequested = true
	}
	err = rt.finishDispatch(err)
	if err == nil && !rt.isStopping() {
		err = rt.Run(ctx)
	}
	return retainRuntimeOnIncompleteShutdown(rt, err)
}

func retainRuntimeOnIncompleteShutdown(rt *Runtime, err error) error {
	if rt == nil || rt.stopComplete {
		return err
	}
	if err == nil {
		err = ErrDrainTimeout
	}
	return &ShutdownError{Runtime: rt, Err: err}
}
