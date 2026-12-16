# Protocol transports

Choose the transport by what the peer sees on the wire. One runtime owner drives the socket, handles completions and runs callbacks. The application decides when a peer has acknowledged a message and whether the protocol permits a retry.

| What the protocol needs | Use |
|---|---|
| A TCP byte stream with application-defined encoding | `ByteStream` delivers arbitrary fragments and adds no prefix on output. |
| Length-delimited TCP messages | `Framed` delivers BinaryStream chunks or complete messages. [Native framed streams](native.md) |
| One addressed packet per send or receive | `Datagrams` preserves UDP boundaries and reports path and ECN metadata. |
| Bounded protocol work triggered by input, capacity or a deadline | Mount a `Driver` alongside the transport. |

Keep the pointers returned by `NewDriver` and `NewDatagrams`. A driver wake targets one scheduled receiver, and each datagram host manages its own packet slots. Copying either struct breaks that identity. `NewRuntime` rejects a copied service with `ErrInvalidHandlerGraph`. A bound `ServeMux` panics with the same error before adding callbacks. [Service identity test](../mux_registration_test.go)

Embedding `*urex.Driver` or `*urex.Datagrams` directly in a handler exposes that service to runtime binding. Use a named field such as `driver *urex.Driver` to hold a reference without registering it. If several handlers or middleware paths expose the same service, its first occurrence determines its place in the service order. A bound `ServeMux` can add handlers that share an existing service. [Driver registration test](../driver_test.go)

## Raw streams

Bind `RuntimeOptions.Stream` to a `ByteStream` and supply a policy with the same resident capacity; `Stream` and `Framed` are mutually exclusive. `OnData` and `OnReceipt` replace `HandleData` and `HandleWritten` while lifecycle handlers still run, `Runtime.Send` returns `ErrFramedOnly`, and the profile supports one listener and rejects application timers. In `OnData`, parse `chunk.Bytes()` before returning or call `chunk.Retain()` during the callback. The returned `InputLoan` keeps those bytes read-only until `Return`. Reads may split or combine application messages.

`OnOpen(endpoint, admission)` receives the actual connection once transport setup succeeds. It runs after the accept or connect handler returns, even if middleware suppressed downstream notification, and before input delivery. If the handler closes the connection, stops the runtime or the admission expires, activation is skipped. Initialize provisioned state or wake a driver here. Perform guarded protocol startup and sends in `Driver.Step`. Keep `OnOpen` free of runtime or policy calls and application callbacks. Receive retries do not repeat it. A finalizer may see a connection that never opened, and a handler that ends input during accept or connect can trigger `OnEnd` before `OnOpen`. [Guarded two-byte reply](../examples/guarded-runtime/README.md)

Use `Borrow`, `Commit` and `TrySend` for output. An empty record completes in FIFO order without writing a byte. A successful send transfers the record and returns a receipt. `End(Output)` drains accepted output before half-close, so the peer can continue sending. [Receipt ownership](native.md#output) · [Stream examples in the tests](../byte_stream_test.go)

## Bounded protocol service

Create a `Driver` with `NewDriver` and mount its `Middleware()` before `NewRuntime`. It starts ready. Each `Step(now, stopping)` does bounded, nonblocking work and returns a `DriverState`.

| State | Next owner action |
|---|---|
| `Ready` | Run another step in the next eligible round. Leave it false while waiting for input or capacity. |
| `Deadline` | Run when this absolute local time comes due. A zero time clears the deadline. |
| `Retired` | Stop calling this driver. Set this flag only after all obligations the driver owns have settled. |

Call `Wake` on the runtime owner. Repeated wakes coalesce, and a wake issued inside a step survives that step's return. `Run` includes driver deadlines in its wait. Manual pollers must continue polling. Shutdown invokes the optional `Stop` callback once for a live driver, then runs stopping steps until retirement. A blocked stopping driver needs a wake or deadline to finish when the remaining work becomes runnable.

## Addressed datagrams

Create the host with `NewDatagrams`, mount its `Middleware()`, construct the runtime with `NewRuntime`, then call `BindFD` with a bound IPv4 or IPv6 UDP descriptor. Success transfers the descriptor to the host for its lifetime. On failure the caller still owns it, although socket options may have changed. Each host takes one socket. `OnPacket` receives packets directly.

Each host owns one request context for receiving or waiting for readability. Both send modes can therefore receive while all ordinary request contexts are in use. A receive needs a free input slot and space in the shared submission queue. `DatagramOptions.Receives` sets the number of input slots.

`Borrow(size)` reserves a writable output slot. Fill `PacketDraft.Bytes()` and call `Commit(length, path)` to seal one datagram, including a zero-length one. `DatagramPath.Peer` needs a destination address and nonzero port. IPv4 and dual-stack sockets accept plain and IPv4-mapped forms of an IPv4 address. Use `Interface` for the outgoing interface or IPv6 scope, leave address zones empty, and choose `ECN` for the outgoing packet.

On receive, `view.Info().Local` is the packet's destination when `LocalKnown` is true. On send, `Local` selects a source. For a unicast reply to a broadcast or multicast request, use `urex.DatagramPath{Peer: info.Peer, Interface: info.Interface}`, where `info := view.Info()`. Leaving `Local` unset lets the kernel select a source on that interface. Set it explicitly when the protocol requires a particular local unicast address.

In queued mode, `TrySend` takes ownership on success. Each host has a separate request context for its FIFO head and its writability wait. The host preserves FIFO order across `EAGAIN` and waits for writability before retrying. A short send fails the packet as a unit. On rejection the sealed packet stays with the caller. Return the `PacketReceipt` after the outcome and backing release are both observable.

### Explicit attempts

Select `DatagramOptions.Attempts` for protocols that decide whether each send may be retried. `TrySubmit` publishes exactly one send on success. Any error leaves the original sealed packet with the caller. The host permits one transmit target at a time, including its outstanding cancellation. Multiple protocol connections can share that socket under one owner.

| What the caller observes | Who owns the next action |
|---|---|
| `TrySubmit` returns `ErrWouldBlock` | The caller still owns the sealed packet. Register `PacketWaitSubmit` before parking the producer. |
| `TrySubmit` returns an attempt | The attempt owns the packet. Keep the handle and observe it on `OnAttempt`. |
| `attempt.Observe()` reports `Done` | `Err` is the final logical outcome. `Cancel` or host closure can set it before the target settles. |
| `Released` becomes true | `Written` and `TargetErr` now describe the actual send. `EAGAIN` sets logical `ErrWouldBlock` and preserves the kernel errno in `TargetErr`. An interrupted or short send also ends this attempt. |

`Cancel` acts on this attempt alone. If it changes the logical outcome it calls `OnAttempt` synchronously. A later successful target can still report bytes sent. Callback-requested shutdown runs after the outermost callback and reports its own errors through `HandleError`. `PublishedAt` estimates submission time and `ObservedAt` records when the owner saw completion. Neither establishes peer delivery.

After release, call `Return` to give up the record or `Recover` to obtain the unchanged sealed packet with a fresh generation. Recovery invalidates old aliases. At its final generation the record remains returnable and then retires permanently. `Borrow` can still use any other free record with a generation available. Recheck the actual target result and the protocol's current path, key and retry rules before resubmitting.

After a send reports `EAGAIN`, a producer with another reason to run can make a fresh offer through `TrySubmit`. A producer that needs to sleep can register `PacketWaitSubmit` for socket writability and submission capacity. Use `PacketWaitStorage` when `Borrow` exhausts output slots. Parking requires an `OnWritable` callback. Each host accepts one pending wait.

When `WaitWritable` succeeds, mark the producer as waiting before returning control to the runtime. A wait registered in `OnPacket` can trigger `OnWritable` later in the same `Poll`. The host consumes the wait before invoking `OnWritable`, so the callback can wake the driver or register another wait. A nil error invites a retry, which can still encounter pressure. A non-nil error reports closure or readiness failure. `PacketWait.Cancel` suppresses the pending notification. [Attempt and wait examples](../datagram_attempt_test.go)

### Input and host retirement

Check `view.Info()` before parsing. `Truncated` signals discarded payload, and `ControlTruncated` signals lost ancillary data. On a wildcard bind, including `::ffff:0.0.0.0`, `LocalKnown` requires a complete packet-info message. `ECNKnown` also distinguishes a received zero marking from absent metadata. `LocalAddr()` preserves the numeric zone of a scoped IPv6 bind. Packet paths carry the interface index in `Interface`. An empty UDP payload is a valid datagram.

Payload and control bytes are borrowed for `OnPacket`. Call `Retain` during that callback to hold both until `PacketLoan.Return`. Each callback can issue one loan. Holding every input slot pauses receiving. `Close` stops admission and requests cancellation. Keep polling or drive `Shutdown`, abort drafts and return sealed packets, receipts, attempts and input loans. `Retired()` requires socket closure, settlement of targets and cancellations, and all caller returns. [Packet lifecycle tests](../datagram_test.go)
