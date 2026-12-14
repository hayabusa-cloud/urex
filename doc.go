// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Package urex provides an io_uring runtime for Go 1.27+ on Linux 6.18+.
// Supported architectures are amd64, arm64, riscv64, and loong64.
//
// # Execution surfaces
//
// Choose the surface that owns the required execution policy:
//
//   - [Backend] submits one-shot operations and polls typed [Completion] values.
//   - [LoopBackend] adapts Backend to the general [takt.Loop] interpreter.
//   - [StreamBackend] manages multishot subscriptions, routes, and cancellation.
//   - [Runtime] manages connections, listeners, timers, and [Handler] callbacks.
//
// Runtime also hosts [ByteStream] raw bytes, bounded owner-driven [Driver]
// service, and addressed [Datagrams]. ByteStream shares native record and
// receipt lifetimes with [Framed]; its OnOpen callback initializes native
// bindings independently of optional accept/connect notifications. Datagrams
// uses uring's caller-owned message-header operations. Select
// queued sends or explicit [PacketAttempt] results, scoped cancellation and
// [PacketWait] notifications when the protocol owns retry decisions.
//
// Backend tokens are the exact io_uring user_data values used by [CancelOp].
// If a completion handler can submit more work, match every token returned by
// [Backend.Poll] to its request owner before running the first handler. A new
// submission can reuse a token from anywhere in the returned batch.
// [CQEResult] preserves raw results and selected-buffer identity by value,
// including negative one-shot results. LoopBackend materializes int32 or
// CQEResult values for continuation resumption; this can allocate one box per
// completion. Native Backend polling avoids that conversion.
//
// StreamBackend and the Backend returned by [StreamBackend.Backend] share a
// completion queue. Both Poll methods preserve the other's completions in
// bounded queues. Callers using both surfaces must serialize and drive both;
// [iox.ErrWouldBlock] can mean the other surface must drain before more
// completions can be read. Queued completions are returned before another ring
// wait, so a poll-level error is returned with zero completions.
//
// Direct Backend and StreamBackend callers own their started ring and stop it
// with Ring().Stop. Runtime callers use [Runtime.Stop] or [Runtime.Shutdown].
// Runtime shares Backend's ring and token discipline, but routes raw Extended
// CQEs directly to handlers. Its route tables belong to the event-loop goroutine.
//
// # Concurrency and lifecycle
//
// Drive a Runtime from one goroutine. [Runtime.Start] binds its context once;
// [Runtime.Poll] advances execution, and [Runtime.Run] owns polling and idle
// backoff. Callbacks run on that same goroutine. A completed shutdown is terminal.
// Before Start, Poll returns [ErrNotStarted]. After Start, a reentrant Poll
// during callbacks dispatched by Poll, Close, ListenFD, or RemoveTimer returns
// [ErrWouldBlock].
// Shutdown from those callbacks records a stop request and returns [ErrWouldBlock].
// After the callbacks return, caller-driven Poll advances retirement by at most
// one drain round per call. Keep polling or call Shutdown directly for the bounded
// drain. Other outer dispatches run that drain before returning.
// External Close also returns deferred shutdown errors. ListenFD keeps
// its successful admission result; deferred shutdown errors are reported through
// HandleError, and an incomplete drain retains Runtime ownership for retry.
// HandleStop runs after connection, listener, timer, route, driver and packet-host retirement,
// before Runtime invokes its cancel function and stops the ring; the context
// may already be canceled. A Stop return or HandleStop notification alone does
// not establish terminal shutdown completion.
//
// When a connection starts closing, Runtime invokes
// [DisconnectHandler.HandleDisconnect] once on its root handler, then cancels
// or drains every live receive, send, and connect target. The descriptor and
// backing storage remain owned until each target's terminal
// CQE; a cancellation completion alone does not retire its target. Receive
// routes keep unpooled backing reachable even after logical disconnection.
// Once targets settle, Runtime closes the descriptor synchronously and delivers
// [CloseHandler.HandleClose]. Listener accepts and timer reads follow the same
// settlement-before-close rule.
// Conn and Listener carry borrowed descriptor identities. Successful ListenFD
// transfers descriptor ownership to Runtime, which closes it at retirement;
// a failed drain does not transfer that ownership back to the caller.
//
// If the bounded drain expires, Shutdown returns [ErrDrainTimeout] and Stop
// reports it through [ErrorHandler.HandleError]. Ownership remains with the
// Runtime; retry from the same goroutine. [ListenAndServe] returns a
// [ShutdownError] containing that Runtime when its drain is incomplete.
//
// # Send admission and buffer ownership
//
// [Runtime.Send] copies accepted data before returning, so callers can reuse
// their input slice. Per-connection limits are [RuntimeOptions.MaxPendingSends]
// and [RuntimeOptions.MaxPendingSendBytes]. Admission allocates a record ring
// and payload arena at those limits: by default, 256 records and 1 MiB per
// connection. Idle connections retain that storage until retirement.
//
// Accepted sends reuse the storage. An arena wrap uses two ordered I/O segments
// and still produces one [WrittenHandler.HandleWritten] event for the logical
// send. Partial writes retain the logical send's entire storage until completion.
//
// [ErrSendQueueFull] rejects a send before copying. A payload over the byte
// limit can never fit. For a payload within the limit, retry after HandleWritten
// and check the result. Send can return [iox.ErrWouldBlock] after accepting the send
// if the ring lacks a submission slot or a request context. Poll or Run retries
// the accepted send automatically. Resubmitting it would duplicate the data.
//
// [DataHandler.HandleData] receives a call-scoped view of runtime-owned memory.
// Do not retain it after the callback. [Conn] and [Listener] are raw descriptor
// identities; do not use them after their disconnect, close, or stop boundaries,
// because the kernel may reuse the integer.
//
// [RuntimeOptions.MaxConnections] provisions read buffers for handler I/O.
// Framed and ByteStream supply their own input buffers. Handler I/O falls back
// to owned storage when [ReadPool] is exhausted. [AlignBufferSize] normalizes
// pooled and fallback read sizes.
// Use [MaxConnectionsMiddleware] for inbound and outbound admission limits.
// [RuntimeOptions.Policy] binds preallocated [Policy] state, ordered guards,
// capacity reservations and owner-serviced deadlines. Capacity-pressure
// Connect/Reserve rejects before acquisition. Stopped policy state remains
// resident until host settlement, callback return and ticket return; retained
// reservations can require Shutdown retry even after kernel work settles.
//
// [RuntimeOptions.Framed] selects native BinaryStream I/O with matching Policy
// capacity. [Framed.Borrow] and [Draft.Commit] construct immutable records;
// [Framed.TrySend] transfers only on nil and always returns a [Receipt] for
// accepted work. Its [SendResult] separates Done from Released. [InputChunk]
// views borrow shared input; [InputLoan] retains it explicitly. [Framed.End]
// closes one direction with reserved control capacity. Raw Send is rejected
// on this profile, and native chunk/receipt callbacks replace data/written
// handlers. It supports one listener and no registered application timers.
// Select [FramedOptions.Messages] for whole-message [Inbox] input; [Message]
// retains storage through Take until Return. Multiple input blocks receive into
// unused suffixes while earlier ranges remain retained. [Framed.Abort] stops an
// exact endpoint while preserving outstanding return obligations.
// [Policy.DrainObservations] exports a bounded scalar history; drops cannot
// suppress mandatory cleanup and are counted separately from saturation.
//
// # Effects, sessions, and context
//
// [EffHandler] and [EffMiddleware] execute [kont.Eff] protocols by converting
// them with [kont.Reify] and stepping with [kont.StepExpr]. Protocol stepping
// keeps that expression representation internal; public guards and context APIs
// expose cove expression carriers for composable requirements.
//
// The effect bridge copies direct receive data when it must survive a callback.
// Data arriving while a protocol waits on another effect enters a bounded queue.
// [DefaultEffPendingDataLimit] supplies the default; [WithEffPendingDataLimit]
// replaces it. Overflow reports [ErrEffPendingDataFull] and closes the connection.
// Connection-scoped bridges reject cross-connection acquisition effects with
// [ErrUnsupportedEffect].
//
// [SessionHandler] and [SessionMiddleware] advance [sess] endpoints alongside
// runtime events. They provide workflow control, not a wire codec or automatic
// mapping between socket payloads and sess.Send or sess.Recv.
//
// [ConnContextMap] supplies connection metadata. Install [WithConnContext]
// before guards that read it. [GuardMiddleware] accepts closure-based rules;
// [GuardExprMiddleware] accepts composable expression rules.
//
// # Middleware and framing
//
// [Middleware] wraps a [Handler]. [Apply], [Chain], [Middleware.Left], and
// [Middleware.Right] preserve ordering; [MiddlewareIdentity] leaves a handler
// unchanged. [HandlerTree] composes middleware from root to leaf.
// Runtime-aware handler instances belong to one runtime for their lifetime.
// [RuntimeBinder] exposes BoundRuntime and BindRuntime so graph admission can
// reject a conflicting owner with [ErrHandlerBound] before changing bindings.
//
// Per-event wrappers receive the downstream handler as next. Go permits them
// to retain it or call it multiple times. Shallow-handler correspondence is
// restricted to wrappers that call next at most once per event, never retain
// it, and terminate local processing when suppressing an event. Middleware
// composition does not redefine iox outcomes, kont/cove suspensions, or takt
// execution semantics.
//
// [FramerMiddleware] recovers stream messages through [framer] under
// [DefaultFramerBufferLimit]; [FramerMiddlewareWithLimit] sets an explicit bound.
// [MessageBoundaryMiddleware] supports custom boundaries under
// [DefaultMessageBoundaryBufferLimit], configurable with
// [WithMessageBoundaryBufferLimit]. BinaryStream assembly reserves capacity
// in iobuf tiers, using the requested size above the largest tier. Packet and
// custom-boundary buffers grow with append. Framing identifies message
// boundaries. The application protocol defines the meaning of each message
// and what constitutes a peer acknowledgment.
// Handlers returned by both framers, [MaxConnectionsMiddleware],
// [IdleTimeoutMiddleware], and [ConnectionTrackingMiddleware] implement
// [ConnFinalizer]. Runtime retires their state before disconnect callbacks even
// when notifications are suppressed. Active callback borrows remain valid.
// Custom state owners may implement the finalization hook; it does not replace
// kernel target-completion obligations.
//
// [WithConnContext] wrappers sharing one [ConnContextMap] in a runtime
// share one entry from the first delivered Accept throughout Disconnect.
// After the root Disconnect callback returns, Runtime removes the entry
// and discards ordinary effect and session suspensions, even when
// delivery was suppressed. Effects waiting for close completion remain until
// physical close. After the root Close callback returns, Runtime discards any
// remaining waiter for the retired connection without resuming it or affecting
// a replacement connection. Standalone handlers require their cleanup events.
//
// # Completion outcomes
//
//   - Non-negative result, no MORE: nil, or a final stream event.
//   - Non-negative result, MORE: [iox.ErrMore] on raw one-shot decoding;
//     [takt.StreamCompletion.More] indicates a live multishot route.
//   - Negative EAGAIN: [iox.ErrWouldBlock].
//   - Other negative result: [zcall.Errno].
//
// A non-negative result may be zero. [iox.ErrMore] describes continued operation
// liveness independently of the result value.
// [CQEResult.BufferMore] describes partial consumption of a selected buffer;
// it is distinct from route liveness. Raw results, buffer IDs, and groups
// survive the backend boundary.
//
// # Runtime observations
//
// [RuntimeWorld] records connection, buffer, route, listener, timer, and
// lifecycle state for tests and debugging. [RuntimeWorldValid],
// [RuntimeWorldPreorder], and [RuntimeWorldExtends] check these snapshots.
// [ObserveIndexedRuntimeWorld] adds finite step credit for cove checks.
//
// These adapters only observe: they do not schedule work, classify outcomes,
// transfer resources, or map session payloads. Use [cove.Force] and
// [cove.CheckForcingTransition] for invariants, [cove.StepWithIndex] and
// [cove.StepExprWithIndex] for suspension frontiers, and [cove.Relate] and
// [cove.CheckCompletedRelation] for finite relations after completion. A route
// observation can support an invariant; it does not establish a general
// implementation proof.
package urex
