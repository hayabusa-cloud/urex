# Protocol transports

Choose a transport by the unit your protocol exchanges. One goroutine owns the runtime, drives socket I/O and runs callbacks. Your protocol defines how peers acknowledge messages and when a retry is safe.

| What the protocol needs | Use |
|---|---|
| A TCP stream with your own encoding | [`ByteStream`](#raw-streams) delivers byte ranges as they arrive and adds no prefix on output. |
| Length-delimited TCP messages | [`Framed`](native.md) decodes `framer.BinaryStream` into chunks or complete messages. |
| One addressed packet per send or receive | [`Datagrams`](#addressed-datagrams) preserves UDP boundaries and reports path and ECN metadata. |
| Work triggered by input, available capacity or a deadline | Run a [`Driver`](#bounded-protocol-service) alongside the transport. |

For example, a TCP client can send a request, close its write side and keep reading. The [guarded server](../examples/guarded-runtime/README.md#follow-one-reply) uses the end of input to check the request length. The [framed peers](../examples/native-framed/README.md) use length prefixes to exchange several messages before closing.

## Raw streams

Create a `ByteStream` with `NewByteStream`, assign it to `RuntimeOptions.Stream` and supply a [policy](policy.md) with the same resident capacity. Choose either `Stream` or `Framed`. A raw stream supports one listener and no application timers.

`OnData` and `OnReceipt` take the place of `HandleData` and `HandleWritten`. The usual connection lifecycle handlers still run. Use the stream for output because `Runtime.Send` returns `ErrFramedOnly`.

Each read may split a message or combine several. In `OnData`, parse `chunk.Bytes()` before returning or call `chunk.Retain()` during the callback. The returned `InputLoan` keeps those bytes valid and read-only until `Return`.

For output, `Borrow` a buffer, fill it, call `Commit` and offer the record with `TrySend`. Success transfers the record to the runtime and gives you a receipt. An empty record completes in queue order without writing a byte. `End(endpoint, urex.Output)` drains accepted output before closing the write side. The peer can still send data. [Receipt ownership](native.md#output) · [Stream tests](../byte_stream_test.go)

### Opening a stream

`OnOpen(endpoint, admission)` identifies the connection after transport setup succeeds. It runs after the accept or connect handler returns and before input delivery, even if middleware suppressed the downstream notification. Use it to initialize state or wake a driver. Keep runtime calls, policy calls and application callbacks out of `OnOpen`. Start guarded work and send data in `Driver.Step`.

The runtime skips activation if the handler closes the connection, requests a stop or lets the admission expire. Retrying a receive never repeats `OnOpen`. A finalizer can see a connection that never opened. If a handler ends input during accept or connect, `OnEnd` can run before `OnOpen`.

## Bounded protocol service

Create a `Driver` with `NewDriver` and mount its `Middleware()` before `NewRuntime`. It starts ready. Each `Step(now, stopping)` does bounded, nonblocking work and returns a `DriverState`.

| State | Next owner action |
|---|---|
| `Ready` | Run another step in the next eligible round. Leave it false while waiting for input or capacity. |
| `Deadline` | Run when this absolute local time comes due. A zero time clears the deadline. |
| `Retired` | Stop calling this driver. Set this flag only after all obligations the driver owns have settled. |

Call `Wake` on the runtime goroutine. Repeated wakes coalesce, and a wake issued during a step survives its return. `Run` includes driver deadlines when deciding how long to wait. If you drive the loop yourself, keep calling `Poll`.

Shutdown calls the optional `Stop` callback once for a live driver, then runs stopping steps until the driver retires. If a stopping driver has to wait, arrange a wake or deadline so it can finish.

## Addressed datagrams

Create the host with `NewDatagrams`, install its `Middleware()`, then call `NewRuntime`. Pass a bound IPv4 or IPv6 UDP descriptor to `BindFD`. Each host takes one socket. Success transfers ownership of the descriptor to the host. On failure you still own it, although socket options may have changed.

`OnPacket` delivers one datagram per callback, including empty packets. Read `view.Bytes()` for the payload and `view.Info().Peer` for the sender. Check [truncation and loan lifetimes](#input-and-host-retirement) before keeping the data. [Loopback exchange](../examples/README.md#observe-packet-boundaries)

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

## Registering drivers and datagram hosts

Keep the pointers returned by `NewDriver` and `NewDatagrams`. A driver wake targets one scheduled receiver, and each datagram host manages its own packet slots. Copying either struct breaks that identity. `NewRuntime` rejects a copied service with `ErrInvalidHandlerGraph`. A bound `ServeMux` panics with the same error before adding callbacks. [Service identity test](../mux_registration_test.go)

Embedding `*urex.Driver` or `*urex.Datagrams` directly in a handler exposes that service to runtime binding. Use a named field such as `driver *urex.Driver` to hold a reference without registering it. If several handlers or middleware paths expose the same service, its first occurrence determines its place in the service order. A bound `ServeMux` can add handlers that share an existing service. [Driver registration test](../driver_test.go)
