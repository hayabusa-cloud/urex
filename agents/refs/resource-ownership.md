# Resource Ownership

Sources: [operation carriers](../../operation.go), [Backend completion](../../backend.go), [stream completion](../../stream_backend.go), `Runtime.ListenFD`, `onConnect`, `beginClose`, `submitClose`, `shutdown`, and `ReadPool`; [close(2)](https://man7.org/linux/man-pages/man2/close.2.html) and [io_uring cancellation](https://man7.org/linux/man-pages/man7/io_uring_cancelation.7.html).

## Acquired Results

The optional [native framed profile](../../docs/native.md) adds these resource transitions on the same Runtime owner:

```text
Draft --Commit--> Record --TrySend(nil)--> host-owned record + Receipt
TrySend(error) -> caller retains Record; no receipt
retire receipt iff Done and Released and explicit Return
reuse input iff host read settled and callback ended and retained loans = 0
retire resident iff host/cancel targets settled and callbacks ended and all charges returned
```

Its [provider code](../../native.go) supplies fixed iobuf storage and affine draft/record/input-loan handles. [Host integration](../../native_runtime.go) preserves unfinished output suffixes, borrowed decoder input and directional end under pressure. Receipt outcome can precede host release; shutdown cannot reclaim caller-held loans. These are source obligations and tested contracts, not a mechanized Go/kernel refinement theorem.

The ordinary [accept](https://man7.org/linux/man-pages/man3/io_uring_prep_accept.3.html) and [openat](https://man7.org/linux/man-pages/man3/io_uring_prep_openat.3.html) operations selected by these carriers return newly installed descriptors. Request storage and acquired descriptors have separate owners and retirement conditions.

| Surface and operation | Successful result | Ownership duty |
|-----------------------|-------------------|----------------|
| Backend AcceptOp / OpenAtOp | `Completion.Value.Res >= 0` is the fd | Caller owns the descriptor; use or transfer it explicitly, then close it when its own operations settle. |
| LoopBackend accept/open | `takt.Completion.Value` contains that fd as `int32` | The adapter preserves the same caller duty; interpreter exit does not close the result. |
| StreamBackend AcceptMultiShotOp | Each `HasValue` event carries an fd in `Value.Res` | Account for every descriptor, including a successful terminal event. Ending the route does not close earlier results. |
| Runtime HandleAccept / HandleConnect | Borrowed `Conn` identity | Runtime owns the descriptor. Request close through Runtime. A successful accept observed after a stop request is closed before admission. |

Fd zero is valid. Cancellation can race a successful acquisition: continue draining and either adopt or close every successful result. The target’s terminal completion ends its operation. The owner also consumes every accepted cancel or poll-remove reply naming that token before its request storage can be reused. Each acquired descriptor remains with the caller. Keep acquired descriptors separate from the listener/directory operands that produced them.

Copying `CQEResult` copies scalar evidence. It neither duplicates descriptor ownership nor copies selected-buffer payloads; buffer reuse still requires the operation's buffer-release evidence.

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
