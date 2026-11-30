# Middleware safety

## Buffer lifetime

`HandleData` borrows its byte slice until the callback returns. A decoder may reuse that backing on the next message, even in the same read. Copy any bytes you queue for later. A mutable view passed to several handlers is shared with the handlers that run after you.

## Connection lifetime

`Conn` and `Listener` identify descriptors that Linux can reuse. A saved number cannot identify a later admission. Borrow a `Conn` while its connection is live and use a policy `Endpoint` when work needs to identify the same admission across owner turns. [Endpoint identity](../policy.md)

| When | What the runtime-bound handler can rely on |
|---|---|
| Closing begins | Runtime invokes reachable `ConnFinalizer` instances before disconnect delivery and fd reuse. The built-in framers discard buffered input, the connection limit returns its slot, and tracking removes idle timestamps and participant membership. A participant already borrowed by an active callback stays valid through its return. |
| Disconnect is delivered | `WithConnContext` keeps the entry visible to the downstream disconnect handler. The runtime removes any remaining entry after the outer callback returns, even if delivery was suppressed. It also discards remaining session and effect state, except an effect waiting for physical close. |
| The descriptor closes | A close waiter can resume on the delivered close event. If that event is suppressed, the runtime discards the original waiter. |

A custom `ConnFinalizer` must tolerate an absent entry, release only its own state, and preserve active borrows. The hook cannot call runtime methods or forward handler events. In-flight kernel requests retain their backing until target completion. Standalone handler chains are responsible for delivering lifecycle events and cleaning up their state. [Finalizer contract](../../runtime_bind.go)

## Ordering

A runtime-bound mux stops forwarding the current accept, connect, data, or written event when an earlier callback closes that connection. Its disconnect and close callbacks still fan out. A runtime-bound decoder also stops delivering later messages from the same read after a downstream close. [Composition examples](patterns.md)

## Error outcomes

For a nonempty raw `Runtime.Send`, the return value determines who owns the retry.

| Result | Caller action |
|---|---|
| `nil` or submission-pressure `ErrWouldBlock` | The runtime accepted a copy. Continue driving it. Sending the bytes again can duplicate the write. |
| `ErrSendQueueFull` | The runtime refused the bytes before copying. Retry a payload that fits after `HandleWritten` and check the result. Split a payload larger than `MaxPendingSendBytes`. |
| Terminal error | Handle the reported failure. A local write completion alone cannot establish peer delivery. |

A handler retaining refused bytes from `HandleData` needs its own bounded copy. Native `Framed.TrySend` has a different transfer point. [Framed output](../native.md#output)
