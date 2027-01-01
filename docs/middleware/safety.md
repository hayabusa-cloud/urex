# Middleware safety

## Buffer lifetime

`HandleData` borrows its byte slice until the callback returns. A decoder may reuse that backing on the next message, even in the same read. Copy any bytes you queue for later. A mutable view passed to several handlers is shared with the handlers that run after you.

If a boundary function or message callback feeds the same decoder on the same connection, the decoder copies the nested input and keeps its context. It finishes the current batch first, then processes queued events in arrival order. Other connections can still deliver messages immediately.

The buffer limit covers the incomplete message, unread bytes in the batch and queued input. A complete message leaves the budget before its callback starts. `MessageBoundaryMiddleware` charges one byte for each queued empty event. `FramerMiddleware` ignores empty input. Overflow or disconnect drops the remaining input and leaves the current message valid until the callback returns.

Both decoders discard pending input for every connection before forwarding `HandleStop`. A callback already in progress keeps its message until it returns. Calling `Runtime.Stop` during dispatch requests shutdown. The current batch can still run while its connection stays live.

## Connection lifetime

`Conn` and `Listener` identify descriptors that Linux can reuse. A saved number cannot identify a later admission. Borrow a `Conn` while its connection is live and use a policy `Endpoint` when work needs to identify the same admission across owner turns. [Endpoint identity](../policy.md)

| When | What the runtime-bound handler can rely on |
|---|---|
| An accept, connect, data or written event reaches `ServeMux` or `CombineHandlers` | Callbacks run in order. Closing this connection skips the remaining callbacks for the event, even if a new connection reuses its descriptor. Closing another connection or requesting stop alone preserves delivery. Disconnect and close notifications still reach every registered path. |
| An effect write completes | The first delivery to the waiting `EffHandler` consumes the receipt. `PerformSend` gets the original byte count even if middleware changes `n`. If every path skips the waiter, the runtime discards the wait and closes the original connection when the outer written callback returns. Suppressing a public `Runtime.Send` notification leaves the connection open. |
| Closing begins | Runtime invokes reachable `ConnFinalizer` instances before disconnect delivery and fd reuse. The built-in framers discard buffered input, the connection limit returns its slot, and tracking removes idle timestamps and participant membership. A participant already borrowed by an active callback stays valid through its return. |
| Disconnect is delivered | All `WithConnContext` wrappers sharing a map in one runtime see the same entry through the outer disconnect callback. The runtime removes it once that callback returns, even if delivery was suppressed. It also discards remaining session and effect state, except an effect waiting for physical close. |
| The descriptor closes | A close waiter can resume on the delivered close event. If that event is suppressed, the runtime discards the original waiter. |

If two paths share a tracking collection in one runtime, only the first visit for each live connection calls `newState`. Both paths forward the accept while the connection stays live. If the first handler removes the participant, a buffered second path leaves it removed even after another connection arrives. Call `ConnectionTrackingMiddleware` separately for independent collections. When calling a standalone handler, deliver each accept once.

An earlier `OnClose` callback can open a connection on the same descriptor and add its participant. Once registered, `ConnectionTrackingMiddleware` forwards the old close without removing the new participant. Let the runtime handle cleanup when closing begins. Passing a runtime to a middleware constructor alone leaves cleanup with the standalone handler until registration.

A custom `ConnFinalizer` must tolerate an absent entry, release only its own state, and preserve active borrows. The hook cannot call runtime methods or forward handler events. In-flight kernel requests retain their backing until target completion. Standalone handler chains are responsible for delivering lifecycle events and cleaning up their state. [Finalizer contract](../../runtime_bind.go)

## Ordering

A runtime-bound mux stops forwarding the current accept, connect, data, or written event when an earlier callback closes that connection. Its disconnect and close callbacks still fan out. A runtime-bound decoder also stops delivering later messages from the same read after a downstream close. [Composition examples](patterns.md)

`GuardMiddleware` and `NewGuardedCodeDispatcher` give the registered guards one snapshot of the connection metadata for the event. If a guard closes the connection and returns true, the runtime stops before the next guard. This also applies between guards inherited from different tree prefixes. Each `cove` expression controls its own operands. Register predicates separately when they need a lifetime check between them.

When two paths reach the same registered effect or session handler, it starts one protocol per connection. If a buffered path revisits A after B arrives, A keeps its original protocol. Middleware forwards each live accept, even if a session finishes immediately or its guard rejects it. Install separate instances for independent protocols. Route data to each protocol once per intended input. Two data deliveries remain two inputs.

`mux.OnAccept(h.HandleAccept)` registers only the callback. If `h` already uses the same runtime as `mux`, it checks that the connection is live before calling the protocol factory. Registering `h` later with `mux.Handle(h)` preserves the pending operation and the original session peer while that connection stays live.

If `h` starts a protocol without a runtime, the first runtime binding ends that protocol and discards its pending operation. The next live accept starts a new protocol. [Registration tests](../../protocol_reentry_test.go)

Effect and session handlers and their middleware start a protocol in two steps. The factory returns a computation, then `kont.Reify` runs it to the first operation or return. If the factory closes the connection, a runtime-bound handler skips the computation. If the computation closes it, the handler discards any yielded operation before calling its guard.

The handler checks the original connection again after a successful guard, before advancing or storing the operation. Reusing the descriptor during any of these callbacks cannot transfer the old protocol to the new connection.

An `EffHandler` takes a pending reply before calling its guard. A nested callback cannot answer that wait again. Data delivered while checking the reply or resuming a read or write waits in arrival order under [the pending input limit](../../agents/guide/code-rules.md#effect-bridge). Rejection and overflow remove the wait before `HandleError` runs.

### Buffered callbacks during error or disconnect

Ordinary work ends when a policy stops an endpoint or the runtime begins closing the connection. On policy failure this happens before `HandleError`. If a wrapper flushes buffered events during notification, runtime-bound handlers apply these rules.

- `MaxConnectionsMiddleware` ignores late accepts and connects. A late accept cannot run a filter, create a context, register a participant or start a protocol.
- Decoders ignore further input, even a suffix that would complete a message. Guards and code dispatchers skip predicates and event-code extraction.
- `WithConnContext` and `IdleTimeoutMiddleware` ignore late activity. A new connection on the same descriptor cannot inherit the old idle timestamp.
- `WakeSession` returns false. Effect and session handlers ignore further data and write callbacks. These callbacks cannot run a reply guard, queue input or displace a pending close. The close waiter can still resume on `HandleClose`.

## Error outcomes

For a nonempty TCP write, check the result of `Runtime.Send` before deciding whether to retry. The runtime can accept a copy even when the kernel submission has to wait.

| Result | Caller action |
|---|---|
| `nil` or `iox.ErrWouldBlock` | The runtime accepted a copy. Keep driving the loop. On submission pressure, `Poll` retries while the connection stays open. Resending the bytes can duplicate the write. |
| `ErrSendQueueFull` | The runtime refused the bytes before copying. For a payload that fits, retry after `HandleWritten` on this connection and check the result. Split a payload larger than `MaxPendingSendBytes`. |
| Terminal error | Handle the reported failure. A local write completion alone cannot establish peer delivery. |

If you plan to retry bytes borrowed from `HandleData`, save a bounded copy before returning from the callback. With `ByteStream` and `Framed`, a failed `TrySend` leaves the record with you. You can retry that record or release it. [Record ownership](../native.md#output) · [Retry a write](../../agents/skills/retry-a-write.md)
