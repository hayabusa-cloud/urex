# Runtime

## Use When

Choose connection lifecycle, ordered handlers/middleware, timers, bounded send storage and effect/session bridges. Runtime routes backend-owned Extended CQEs directly; it does not run through `takt.Loop`.

## Owns

Runtime owns admitted connections/listeners, buffers, pending submissions, routes, timers and bridge state. The caller owns one lifecycle goroutine and application policy. Construct the handler graph before `NewRuntime`; custom runtime-aware nodes expose binding and children through the public contracts. Successful `ListenFD` transfers descriptor ownership.

## Admission

`NewRuntime` starts the underlying ring. `Start(ctx)` binds one lifecycle context; drive Poll and shutdown from that same owner, or use Run. `RuntimeOptions.MaxConnections` provisions the handler read pool; `MaxConnectionsMiddleware` enforces connection admission.

`Listen` and `Connect` resolve host and service names synchronously before socket setup. Resolve them before entering a bounded owner callback and pass a numeric IP address and port.

An optional [Policy[S]](../../docs/policy.md) binds finite resident state and inbound/outbound admission before publication. It owns typed locals, resource tickets, guards and indexed deadlines independently of Handler routing. Capacity-pressure Connect/Reserve returns would-block before acquisition; stopped residents remain charged until host settlement, callback return and ticket return. Add [Framed](../../docs/native.md) for the native BinaryStream profile: fixed iobuf storage, borrowed chunks, retained loans, records and independent Done/Released receipts. Raw Send is rejected on that profile; typed TrySend transfers only on nil.

Enable Messages for whole-message input through Inbox. Take releases queue capacity; Message.Return releases the outstanding message and its retained storage. Assembly reserves its completion envelope before consuming a header. See the [native recipe](../recipes/native.md) for input modes, deadlines, bounded observations and checked finite workflows.

Use `ByteStream` when the protocol owns its byte framing. `Framed` and `ByteStream` are mutually exclusive native stream profiles that bypass `HandleData`/`HandleWritten`, reject `Runtime.Send` with `ErrFramedOnly`, and reject `RegisterTimer` and a second listener with `ErrInvalidParam`.

Mount `Driver` for bounded protocol service or `Datagrams` for UDP before constructing the runtime. Keep the original pointers throughout setup and use. Each service registers once across [embedded handlers and middleware](../../docs/transports.md). A driver deadline bounds the sleep requested by `Run`.

`Datagrams.BindFD` transfers the UDP socket on success. Each host owns a receive context, so a quiet socket can stay armed while its neighbors receive. [Receive capacity and reply addresses](../recipes/protocol.md#udp-receives-and-replies)

Choose the UDP send mode at setup. `TrySend` accepts a packet into the host queue. `TrySubmit` publishes an explicit attempt on success. In attempt mode, a producer that parks must configure `OnWritable` and register its wait. After cancellation, read the final target result once `Released` is true and before returning or recovering the packet. [UDP sends](../recipes/protocol.md#udp-sends) · [Transport contracts](../../docs/transports.md)

On the raw handler path, `Runtime.Send` copies an accepted nonempty payload. Both success and submission-pressure `iox.ErrWouldBlock` leave that copy with the runtime. Let the owner poll it. `ErrSendQueueFull` rejects before copying. [Send admission](../core.md#admission-and-outcomes)

Raw writers waiting for submission capacity take turns in FIFO order. A short write, a submitted request that returns `EAGAIN` and a queued successor all yield to existing waiters. With `k` connections ahead, a continuously eligible writer gets a turn within `k + 1` successful raw SEND submissions. [Service assumptions](../../spec/service.md#waiting-raw-sends)

Each runtime reserves one request context for queued writes. Raw FIFO retries and the native stream pump use it first. Direct raw `Send` attempts use ordinary contexts. Silent reads can fill the ordinary pool and still leave a queued write able to post if it gets a submission queue entry. The reserve stays busy until the write and any cancellation naming it settle. The native pump resumes at the first refused prepared read or write. When a front read waits while a write posts and another waits, only the writer order advances. The pump checks each direction separately while the orders differ. Decode once per resident on its output visit. With no refusal both orders reset to slot zero. [Writes](../../spec/service.md#native-send-admission) · [Reads](../../spec/service.md#native-receive-admission)

Raw reads also wait in FIFO order. They can post as soon as the last waiting writer posts. This keeps a silent read from taking a returned context needed by a pending reply. A sustained write backlog can delay reads. [Raw receive admission](../../spec/service.md#raw-receive-admission)

Deferred retries share a submission pass. The first capacity refusal leaves that request and later work pending. Continue polling even if the pass made no progress. Completions, native streams, datagrams and drivers have their own service opportunities. [Retry order and assumptions](../../spec/service.md#deferred-submissions)

## Observations

When the ring wait succeeds, Poll returns nil even with zero reaped CQEs if it advances a closing connection or timer, admits or retires deferred pending work, expires a policy deadline, advances native stream or datagram work, steps a ready or due driver, or accepts a callback stop request whose initial drain round has no error. A send that expires at submission can make its receipt returnable on that turn. A pending cancellation or a retry refused for lack of capacity alone leaves the poll idle. Poll returns `ErrWouldBlock` on an idle turn or on reentry after Start.

`HandleAccept` and `HandleConnect` borrow Conn identities. Runtime owns the descriptor. `HandleData` borrows bytes for the callback. `HandleWritten` reports one complete logical send. Peer acknowledgment belongs to the application protocol. `HandleDisconnect` can precede target settlement, `HandleClose` follows fd close, and `HandleStop` precedes the final ring stop.

For `PerformSend`, forward `HandleWritten` to the waiting effect handler on at least one path. The first match consumes the original send result. Suppressing every path discards the wait and closes its admission after the outer callback returns.

`HandleError` receives the cause. With the default raw handler, a terminal I/O error on an established connection can arrive while that connection still accepts sends. A broadcast from the callback can spend the last request slot on the failed peer and delay a reconnect. If the reconnect has priority, offer it first. With a bound policy, the failed endpoint has already stopped accepting ordinary work when the callback runs.

## Retirement

Runtime and bound datagram hosts share one private cancellation context. A full ordinary pool still permits the first cancellation. Additional cancellations can use free ordinary contexts while the first is pending. Keep polling for submission queue space and terminal completions.

After a stop request, Runtime closes every newly observed successful accept before connection admission. Only previously admitted connections enter shutdown's disconnect and close callbacks.

Close requests retirement; callbacks and a nil Close result do not alone prove every lifetime ended. Runtime settles connection, timer and listener targets before fd retirement. Callback Shutdown is deferred and returns `ErrWouldBlock`. `ErrDrainTimeout` retains ownership for same-goroutine Shutdown/Stop retry. `ConnFinalizer` retires owned middleware state independently of event suppression; it must preserve active borrows and cannot release kernel backing.

When Poll owns the dispatch, it starts retirement after callback exit and advances at most one drain round per call. Return held resources or wake a driver between calls. Terminal shutdown waits for bound drivers to report `Retired` and packet hosts to settle their requests and caller-held resources. Successful terminal release returns nil, and the next Poll returns `ErrClosed`. A direct Shutdown can take over between polls.

## Costs

Send records and payload storage are provisioned at connection admission; accepted payload bytes are copied. Framing and effect bridges can copy retained input. Run and drain use bounded `spin.Wait` pauses then `iox.Backoff`, resetting after progress. Run caps sleep requests by the context deadline and shortest registered timer period; drain uses its shutdown deadline. Shorter bounded sleeps preserve Backoff's counters. These are requested-sleep bounds, not scheduler or completion-latency guarantees. An idle Poll leaves backoff to the caller, including during callback-requested shutdown. Keep setup, steady-state, fragmented-input and overload measurements separate.

With Policy bound, Poll stamps reaped raw progress, services bounded scheduled expiry and gates delivery before retrying ordinary submissions. Run also observes the earliest policy deadline and finite idle ceiling. User Tick suppression does not suppress this service. Custom drivers remain responsible for recurring Poll calls.

## Sources

[Runtime source](../../runtime.go) · [Binding](../../runtime_bind.go) · [Ownership](../refs/resource-ownership.md) · [Service recipe](../recipes/service.md) · [Shutdown recipe](../recipes/shutdown.md) · [Native regression tests](../notes/verification-boundary.md#native-regression-tests)
