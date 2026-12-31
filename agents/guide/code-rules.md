# Code Rules

Use these rules when changing an implementation or binding directly to its low-level API. The [surface guides](../surfaces/INDEX.md) describe the caller’s contract.

## Outcome Partition

| Raw completion | One-shot control outcome |
|---|---|
| Nonnegative `res`, `MORE` clear | `ok` |
| Nonnegative `res`, `MORE` set | `errMore` |
| Negative `res` for `EAGAIN` | `wouldBlock` |
| Other negative `res` | `fail(errno)` |

Native one-shot `Completion.Value` preserves the raw `res` even on error. `LoopBackend` passes ordinary results as signed `int32` and selected-buffer results as `CQEResult`. `StreamCompletion.More` determines route liveness. `HasValue` qualifies `Value`, including a selected buffer on a receive error. `EventErr` can accompany a live route. [Completion values](../refs/completion-routing.md#completion-values)

Check admission and progress before retrying `wouldBlock`. A completed token can retire while the logical operation remains pending. Direct callers record the token of a resubmission. `takt.Loop` resubmits the suspension and rejects completion-level `errMore`. The `sess` transport admits only success and `wouldBlock`. A `fail(error)` permits release when the route's terminal policy discharges that resource. [Outcome rules](../refs/nonblocking-outcomes.md)

## Backend

`NewBackend` sets two fields on `uring.Options` before starting the ring. `NotifySucceed` enables success completions for write-like operations. `MultiIssuers` allows the owning Go goroutine to migrate between OS threads. The caller serializes submission, polling, and ring lifecycle and stops the ring after its requests settle.

| Boundary | Implementation contract |
|----------|-------------------------|
| Operands | Keep buffer backing, iovec arrays and their referenced buffers, and registered-buffer tables valid through target completion. |
| Completion | Deliver `CQEResult` by value with its signed result and any selected-buffer evidence. `LoopBackend` adapts this to `takt` and can box the value. |
| Controls | `CancelOp.Target` names the returned submission token. `PollRemoveOp.Target` names the original poll-add token. Each accepted control has its own completion. For fd-based cancellation, see `uring.AsyncCancelFD`. |
| Polling | Return queued completions before waiting. Idle is `(0, nil)`. A non-idle wait error returns `(0, err)`. On a shared ring, a full foreign queue can return `iox.ErrWouldBlock` until the other poller drains it. |

A caller sharing the ring through `StreamBackend.Backend()` services both polling surfaces serially. Successful accept and open results transfer descriptors independently of the submission token. [Operation inventory](../refs/operation-surface.md) · [Acquired results](../refs/resource-ownership.md#acquired-results)

## StreamBackend

A multishot accept or receive carries a `RouteID` with a token and generation. Check the generation before applying control to a route. On every event, including its terminal event, inspect `HasValue` and `EventErr`. Retire the route when `More` is false. A successful accept transfers its descriptor even on that last event.

Configure a provided buffer ring before subscribing with `ReceiveMultiShotOp`. Retain a selected slot while `CQEResult.BufferMore` is true or any application borrow remains. Preserve foreign one-shot completions in the bounded queue and apply the same queued-delivery and wait-error rules as `Backend`. [Stream recipe](../recipes/stream.md)

## Runtime

`Start` binds one lifecycle context. Drive `Run`, or call `Start` and drive `Poll` and shutdown on the same goroutine. A later `Start` cannot replace that context, and `Start` after terminal stop fails. `Run` and shutdown draining pause with `spin.Wait` until it would yield, then sleep with `iox.Backoff`. Progress resets both stages. With caller-driven `Poll` the owner supplies its own idle policy. Runtime creates nonblocking sockets through `sock`. A handler must return control so the owner can service other work. [Runtime surface](../surfaces/runtime.md)

- **Sends.** Connection admission provisions a bounded byte arena and send records. `Runtime.Send` copies a nonempty accepted payload. Submission pressure can return `iox.ErrWouldBlock` after acceptance. `ErrSendQueueFull` rejects before copying. Preserve FIFO order across arena wrap, clear pointer-bearing slots, and make completed storage reusable before a reentrant `HandleWritten`. Close or stop cleans up accepted work. [Admission and outcomes](../core.md#admission-and-outcomes)
  The [raw queue](../../sendq.go) derives the next contiguous slice from the oldest byte, its written offset and the front record's length. A short write advances only the offset. Keep the entire record charged until completion and copy its identity before a callback can reuse the slot. [Interval proofs](../../proofs/Urex/SendQueue.lean)
- **Receives.** Normalize `ReadBufferSize` to the same `iobuf` tier for pooled and fallback reads. Retain traced backing until the receive target settles. `MaxConnections` sets read-pool capacity. Use a policy or admission middleware to limit connections.
- **Native profiles.** `Framed` and `ByteStream` (`RuntimeOptions.Stream`) are mutually exclusive and require a `Policy` with matching resident capacity. Both reserve a `4N + 2` route table for at most one listener, bypass `HandleData` and `HandleWritten`, reject `Runtime.Send` with `ErrFramedOnly`, and reject `RegisterTimer` and a second `Listen` or `ListenFD` with `ErrInvalidParam`.
- **Retirement.** Disarm a retiring timer and settle its pending read. For a retiring listener, stop rearming accepts and settle its outstanding accept requests. Consume each target’s terminal completion before closing its fd. A fatal accept-rearm failure reports the error and retires the listener. Recycle terminal completion storage. After `ErrDrainTimeout`, the same owner retains routes and backing and can retry shutdown. Completed shutdown is idempotent. [Shutdown](../recipes/shutdown.md)

`Poll` before `Start` returns `ErrNotStarted`. Nested `Poll` after `Start` returns `iox.ErrWouldBlock`. `Poll`, `Close`, `ListenFD`, `RemoveTimer`, `PacketAttempt.Cancel`, native end notifications, and policy failures share the callback-dispatch owner. A callback’s `Stop` or `Shutdown` defers teardown until the outermost callback returns. `Shutdown` reports `iox.ErrWouldBlock`. An external `Close` joins a deferred shutdown error with its own. Admission, cancellation, native end or message transfer, and policy failure keep their original results. `HandleError` receives deferred shutdown errors. An incomplete drain can leave a taken inbox message in the caller’s hands.

`Conn` and `Listener` are borrowed identities. Successful `ListenFD` transfers its fd to the runtime through retirement. Pending connect state clears before `HandleConnect`, so that callback can send. `HandleDisconnect` can precede target settlement. `HandleClose` follows physical close. `HandleStop` precedes lifecycle cancellation and ring stop. [Notification boundaries](../refs/resource-ownership.md#observable-boundaries)

## State Collections

Serialize all `ReadPool` operations on one goroutine. `Acquire(conn)` reports exhaustion if no slot is available. The slice from `Buffer(conn)` expires at `Release(conn)`.

The zero value of `Participants[T]` supports concurrent membership operations. Serialize access to a returned `Participant[T]` on the event loop unless its values provide their own synchronization. `ForEach` holds a shard lock during the callback. Reentering the collection, even through `Runtime.Close` on a tracked connection, can deadlock.

`ConnectionTrackingMiddleware` initializes each shared collection once per delivered accept in a runtime. Forward each live path. Keep visit state separate from membership because earlier handlers can remove rows. The runtime removes membership when closing begins. Later notifications can refer to a descriptor that already has a new participant. Standalone tracking initializes on each delivery and removes membership before forwarding disconnect or close.

## Handler and Middleware

```text
Middleware ~= End(Handler)
identity = MiddlewareIdentity
m.Left(n)  = m after n  with m outermost
m.Right(o) = o after m  with o outermost

AffineMiddleware =
  {m |
    callsNext(m,event,next) <= 1
    /\ noEscape(next,m,event)
    /\ (callsNext(m,event,next) = 0
        -> zeroCallDischarge(m,event,next))}

zeroCallDischarge(m,event,next) =
  named_terminal_branch(m,event)
  /\ discard(sourceContinuation(next))
  /\ resourceCap(sourceContinuation(next)) = identity(empty_Theta)
  /\ sessionCap(sourceContinuation(next)) = identity(Sigma)

HostOnlyMiddleware = Middleware \ AffineMiddleware
MultiCallMiddleware subset HostOnlyMiddleware
```

Middleware is unrestricted ordered host composition. Source shallow handling requires the affine subset above: zero-call branches discharge explicitly, one-call branches consume next once, and the tail runs under next without re-wrapping. Multi-call wrappers require a separate duplication proof over `Theta`, `Sigma`, continuations and completion tokens before claiming source correspondence.

Keep outcome classification with `iox`, reification with `kont`, contextual meaning with `cove`, polling with `takt` and kernel submission with `uring`. A capacity guard requires a positive limit and checks both inbound accepts and outbound connects. Rejection applies at admission and uses the bound runtime’s close authority. Existing connections retain their owners.

Give copied state a per-connection owner, a finite bound, an overload policy and cleanup on disconnect, close or error. Cap shared message slices at the message length so the next handler cannot overwrite the buffered suffix. Expose each runtime-aware node through a public binding path. Use the affine conditions above when claiming shallow-handler correspondence.

`ServeMux` and `CombineHandlers` are fan-out/product surfaces. They are not middleware wrappers. `HandleTicked` combines timer results with logical AND. Capacity-limiting middleware must reject nonpositive limits as invalid configuration; do not describe nonpositive capacity as a normal reject-all runtime policy. Closing rejected work requires a runtime-bound handler graph. Automatic binding traverses built-in composition nodes. An external container exposes runtime-aware children through `RuntimeChildrenProvider` and must be a non-nil pointer. Cyclic traversal identity is keyed by dynamic pointer type and address. Every child returned by that provider must be non-nil. A nil top-level handler selects `NoopHandler`; typed nil pointer nodes and nested nil children are invalid. A runtime-bound `ServeMux` rejects an invalid late registration before binding or callback registration.

Framing retains bounded per-connection copies and cleans them up terminally. `MessageBoundaryMiddleware` must reject accumulation beyond its maximum and delegate cap == len views to protect undispatched suffixes. `FramerMiddleware` has a finite default limit, configurable through `FramerMiddlewareWithLimit` or a stricter `framer.WithReadLimit`. Limits above the largest iobuf tier use exact capacity.

Only the outer data call drives a connection's decoder. [Nested input](../../docs/middleware/safety.md#buffer-lifetime) waits behind unread bytes and shares their limit. Retirement drops both while preserving the active callback's slice through return.

`MessageBoundaryMiddleware` and `FramerMiddleware` are multi-call host middleware: one raw data event may produce several downstream data events. Neither has automatic source shallow-handler correspondence.

## HandlerTree and CodeDispatcher

`Search(code)` selects at most one plan. `SearchGuarded(code)` returns the plan with the `ConnReqExpr` guards accumulated from the root down to the leaf.

Registration must finish before runtime use. `CodeDispatcher` extracts data event codes and forwards non-data events to the fallback handler. Guard failure closes through runtime authority.

Runtime-aware nodes implement owner inspection (`RuntimeBinder.BoundRuntime` for external nodes) and belong to one runtime for their lifetime. New graph admission and late `ServeMux` registration reject conflicting owners before mutating any node or callback list. Custom binders and finalizers must be non-nil pointers. Every child provider needs a non-nil pointer, including wrappers that inherit traversal from an embedded handler. Keep the graph finite and stable during traversal. After binding, use `ServeMux.HandleAny` for late registration and serialize it with runtime use.

`ConnFinalizer` separates owned-state retirement from optional handler events. Runtime deduplicates reachable finalizers by typed pointer identity and invokes them when a connection starts closing, before disconnect callbacks and fd reuse. Both framers, connection limits, idle timestamps and participant membership use this mechanism. A finalizer releases only its own state, tolerates absent state, preserves active callback borrows, and calls no runtime or handler methods. Containers expose children without forwarding their finalizers. This hook does not release kernel target backing or supply missing protocol events.

Install `WithConnContext` before readers. The wrapper, guard middleware and guarded dispatcher bind their explicit `ConnContextMap` to one runtime. Only the wrapper registers cleanup. The first delivered accept publishes the entry for that admission. The runtime removes it after the outer Disconnect callback returns, even if a branch suppressed delivery. Keep maps captured by custom predicates on their owning loop.

The post-Disconnect phase also discards remaining ordinary effect and session suspensions. Close-waiting effects remain until physical close; after the outer Close callback returns, Runtime discards any waiter still belonging to the retired admission. That phase never resumes user code and cannot discard a replacement's state. Standalone handlers retain their event-driven cleanup contract.

Delivered Close resumes its effect waiter once: a pure tail may finish, while any residual effect is discarded with `ErrClosed`.

## Effect Bridge

Start each registered effect or session instance once per accepted connection, even if several paths reach it. Mark the visit before the factory and clear it on the matching disconnect. Preserve downstream accept delivery per live path. Deliver each intended data input once. [Startup and retirement](../formal/reify-runner.md#reify-boundary)

`EffHandler` and `EffMiddleware` start protocols on `HandleAccept` with `kont.Reify` and `step.StartExpr`. On the event loop, `step.Match` identifies the pending operation from the connection view. A write also needs the matching admission and receipt. `SendDataOp`, `RecvDataOp`, `CloseConnOp` and `ThrowProtocol` must name the ambient `ConnContext.Conn`.

A matching `ThrowProtocol` reports `*ProtocolError`. A foreign connection operand reports `ErrConnectionAffinity`. `DialOp`, `AcceptConnOp` and other unhandled operations report `ErrUnsupportedEffect`. For these errors, the runtime-bound bridge saves the ambient admission and discards the failed wait before calling `HandleError`. It requests close only if that admission is still open when the callback returns. A callback can close the connection and admit another with the same fd. [Effect dispatch](../../effhandler.go) · [Admission check](../../runtime_bind.go) · [Descriptor reuse test](../../conn_lifetime_test.go)

`HandleData` lends bytes only for the current call. A direct receive copies the payload, preserving nil and non-nil empty slices. The handler queues owned copies while waiting for a write or close completion. It uses the same FIFO for nested input during a reply guard or the resumption of a read or write. `WithEffPendingDataLimit` sets its positive byte bound. Each empty input costs one byte. Overflow follows the same abort path with `ErrEffPendingDataFull`. Retirement releases the queue.

## Session Bridge

`SessionHandler` and `SessionMiddleware` create an endpoint pair for each connection. A `step.View` carries the connection context with the pending operation. Peer operations use `sess.Advance`. The endpoint transport admits success and `wouldBlock`.

For a [local operation](../../session_observation.go), `takt.AdvanceSuspension` passes the pending operation to the owner. `AwaitObservation` reads the current `tempo` state. `AwaitTransition` proposes one event and reads the candidate state. A `cove` command decides on that observation and the carried context. The owner checks the original admission again before acting.

- On permit, publish the candidate if present, then resume with the same observation. A later block leaves the change in place.
- On hold or an unknown decision, `iox.ErrWouldBlock` keeps the suspension and context. Retry against the latest state.
- On rejection, discard the role. A bound `SessionHandler` also reports a guard violation and closes the original connection. Retirement during the decision prevents both publication and resumption. [Tests](../../session_observation_test.go)

Session workflow is not a wire codec. `sess.Send` and `sess.Recv` stay inside endpoint workflow unless a higher layer maps them to socket payloads. `sess` does not check protocol duality or post-`Close` use; callers or a downstream protocol tool must supply that evidence.

## RuntimeWorld

`RuntimeWorld` is observation-only. It supports tests and debug checks over open, closing, pending, route, timer, listener, and lifecycle sets. It must not schedule, dispatch, classify outcomes, or mutate ownership. A receive-route observation requires `ReadBufferRetained`, which records a traced backing witness separately from scalar reading state; this observation alone is not a garbage-collector proof.
