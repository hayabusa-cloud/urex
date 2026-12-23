# Resource Ownership

Sources: [operation carriers](../../operation.go), [Backend completion](../../backend.go), [stream completion](../../stream_backend.go), `Runtime.ListenFD`, `onConnect`, `beginClose`, `submitClose`, `shutdown`, and `ReadPool`; [close(2)](https://man7.org/linux/man-pages/man2/close.2.html) and [io_uring cancellation](https://man7.org/linux/man-pages/man7/io_uring_cancelation.7.html).

## Acquired Results

Every successful [accept](https://man7.org/linux/man-pages/man3/io_uring_prep_accept.3.html) or [open](https://man7.org/linux/man-pages/man3/io_uring_prep_openat.3.html) below can return **fd zero**. Check the target result even if you requested cancellation. An acquired fd has its own lifetime, separate from the listener or directory used to acquire it.

| Operation | Where to look | Who owns the fd |
|---|---|---|
| `Backend` with `AcceptOp` or `OpenAtOp` | `Completion.Value.Res` | The caller adopts or closes it. |
| `LoopBackend` with either operation | `takt.Completion.Value` as `int32` | The caller collects it even if the interpreter exits. |
| `ReceiveMsgOp` on either backend | [Unix control data](#unix-socket-messages) in the submitted header | The caller collects every received fd before reusing the buffer. |
| `StreamBackend` with `AcceptMultiShotOp` | `Value.Res` whenever `HasValue` is true | The caller adopts or closes each fd, including one delivered with `More == false`. |
| `HandleAccept` or `HandleConnect` callback | Borrowed `Conn` | `Runtime` owns the fd. Request close through `Runtime`. After a stop request it closes late accepts before admission. |

Copying `CQEResult` copies only scalar metadata. It leaves fd ownership and [selected-buffer lifetimes](../recipes/stream.md) unchanged. Close an adopted fd after its own operations settle.

### Unix socket messages

Keep the [message header](../../operation_msg.go) and everything it references reachable and address-stable until the target completes. Wait for that completion even if a cancellation reply arrives first.

**Receive with `ReceiveMsgOp`.** `Res` counts only payload bytes. An empty datagram can carry `SCM_RIGHTS`.

1. To receive at most one fd, set `msg.Controllen = uint64(sock.CmsgLen(4))`. On amd64 and arm64 this offers 20 bytes. The 24 bytes in `sock.CmsgSpace(4)` can fit two fds.
2. After success, collect the fds with `sock.ParseUnixRights(control[:msg.Controllen])` even if `Res == 0` or `msg.Flags & sock.MSG_CTRUNC != 0`. If the protocol requires a complete set and control data was truncated, close every fd you received before requesting another transfer.
3. Check `msg.Flags` for payload truncation too. Restore the offered `Namelen` and `Controllen` before reusing the header.

**Send with `SendMsgOp`.** Keep the referenced storage immutable and the listed fds open through completion. On a Unix stream, include at least one payload byte. A positive short send queues the rights with the prefix. Advance the iovecs by `Res` bytes and omit those rights from the suffix. If they were the only control message, set `msg.Control = nil` and `msg.Controllen = 0`. [Stream send contract](https://github.com/hayabusa-cloud/uring/blob/v0.1.4/agents/boundary/files.md#send-file-descriptors-on-a-unix-stream)

From the module root, run `go test -v -count=1 -timeout 120s -run '^TestBackendReceiveMsgRights$' .`. The [empty datagram test](../../operation_test.go#L475) checks for one fd with truncation using `CmsgLen` and two without truncation using `CmsgSpace`.

## Native records and receipts

The [native framed profile](../../docs/native.md) uses the same `Runtime` owner.

```text
Draft --Commit--> Record --TrySend(nil)--> host-owned record + Receipt
TrySend(error) -> caller retains Record; no receipt
retire receipt iff Done and Released and explicit Return
reuse input iff host read settled and callback ended and retained loans = 0
retire resident iff host/cancel targets settled and callbacks ended and all charges returned
```

The [provider](../../native.go) supplies fixed `iobuf` storage and affine draft, record and input-loan handles. [Host integration](../../native_runtime.go) preserves unfinished output suffixes, borrowed decoder input and directional end under pressure. Shutdown cannot reclaim caller-held loans.

Poll and call `Receipt.Observe`. `Done` fixes `Err`. For a framed send, `Written` excludes the header and can increase until `Released`. When both flags are true, check the final count and call `Receipt.Return` even on failure. If you try earlier and get `iox.ErrWouldBlock`, keep polling and retry `Return`.

[Receipt tests](../../native_receipt_ledger_test.go) cover the Go implementation. A mechanized proof relating Go and kernel behavior remains open.

## Observable Boundaries

| Boundary | Meaning |
|----------|---------|
| `HandleAccept` / `HandleConnect` | Runtime owns the established connection; the callback borrows its identity and may call `Send`. Callback return does not guarantee the connection remains open. |
| Successful `ListenFD` | Accept setup transfers descriptor ownership before `HandleListen`. Deferred shutdown errors go to `HandleError`; `ListenFD` retains its nil admission result. An incomplete drain does not return ownership. |
| `Close` returns nil | Retirement may still be pending. Continue polling or shut down to settle live targets. |
| `HandleDisconnect` | New sends are rejected; target operations and their backing may still be live. |
| `HandleClose` | Targets have settled and the descriptor is closed. The fd is an identity for notification, not authority for I/O or another close. |
| Callback `Stop` / `Shutdown` during `Poll`, `Close`, `ListenFD`, or `RemoveTimer` | Stop is requested; the outer dispatch performs shutdown after callback return. `Shutdown` returns `ErrWouldBlock`. |
| `HandleStop` | Routes, connections, listeners, and timers have retired; Runtime invokes its cancel function and stops the ring after callback return. The context may already be canceled. |
| `ReadPool.Buffer` | The view is borrowed until `Release`. Settle I/O and end borrows before releasing it; Runtime may retain the slot after disconnect. |

## Ownership Laws

- Track connection and listener descriptors, outstanding targets, runtime and accepted-send buffers, token and timer routes, session endpoints, effect suspensions and copied middleware data. Release each resource exactly once at its terminal boundary. Bound retained data and state the overload policy.
- Stop new submissions and settle each target before closing its fd. A raw handler connection can close while an accepted cancellation still pins the target’s request context. For a `Framed` or `ByteStream` connection, Runtime also waits for every accepted cancellation reply for that fd. A caller-held loan can survive the close. [Connection retirement](../../runtime.go) · [Both completion orders](../../native_receipt_ledger_test.go)
- On a drain timeout, retain live routes and backing. Successful `ListenFD` transfers the listener to Runtime, which closes it at retirement.
- `ConnFinalizer` retires framing state before optional `HandleDisconnect` delivery so a new admission cannot inherit old bytes. Kernel backing has its own lifetime. Validate graph owners before binding. Each bound instance has one lifetime runtime owner.
- Borrow `HandleData` input only for the callback and `ReadPool.Buffer(conn)` only until `Release(conn)`. `Participants` synchronizes collection operations. Each element belongs to the event loop. A `ForEach` callback may not reenter the same collection.

`Close` delivers `HandleClose` after target settlement and synchronous fd close. `RemoveTimer` settles the timer read before closing the timerfd. `Stop` drains routes and settles listener accepts. A fatal accept rearm closes the listener once before removing it. `Runtime.Send` retains its copy until completion or terminal cleanup and handles the retry on accepted `iox.ErrWouldBlock`.

The target’s own terminal CQE removes its route once. Recycle its identity only when every control referring to it has also settled. A late cancel CQE cannot recreate the retired route.
