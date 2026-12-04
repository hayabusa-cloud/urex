# Cancellation and Shutdown

Start from the [core retirement contract](../core.md#identity-and-retirement) and the card for the resource owner. Cancellation intent, target completion and resource release are distinct.

The [runner witness](../../examples/runner/README.md) retains target identities through outstanding cancel observations and owns unclaimed accept results after logical drain. It uses an exclusive ring; shared-ring service is a separate contract.

| Owner | Procedure | Unresolved state |
|-------|-----------|------------------|
| Backend / LoopBackend caller | [Record native tokens at submission](../surfaces/loop-backend.md#retirement). Stop admission, cancel or drain accepted targets, and match their terminal completions before closing fds and stopping the ring. | Interpreter exit or a cancel result leaves unsettled targets owned by the caller. |
| StreamBackend caller | Seal admission and call `Drain()`. On `iox.ErrWouldBlock`, service both pollers, handle all results, then retry. This also recovers native routes after `takt.SubscriptionLoop.Drain`. | A nil drain settles streams and shared token controls. The caller still owns other one-shots, raw operations and acquired resources. |
| Runtime owner | Call Shutdown for an explicit result; Runtime drains connection, listener and timer targets before close. | ErrDrainTimeout retains the Runtime and resources; retry Shutdown/Stop on the same goroutine. |
| Driver / Datagrams | Stop admission, drive mandatory retirement, and return caller-held transport capabilities. | A stopped driver or physically closed UDP socket can still have live protocol or storage obligations. |

For one subscription, the direct one-shot owner calls `SubmitCancel(id)` and matches its control token on `Backend.Poll`. When a `takt.Loop` owns the one-shot replies, submit `stream.CancelExpr(id)` through that loop and drive `Loop.Poll`. If the generation has already retired, the expression resumes with `-ENOENT`. Both owners continue driving `StreamBackend.Poll` for the target terminal. The control and target can settle in either order. A hard drain error leaves the live route available for retry. [Cancellation cases](../../direct_drain_test.go)

A callback's Shutdown returns ErrWouldBlock and defers retirement until the callbacks return. When Poll owns the dispatch, it performs at most one drain round per call. On an idle turn, service external wakes or return held resources before polling again. The poll that completes shutdown returns nil on success, and the next poll returns ErrClosed. A direct Shutdown takes over the bounded drain. Stop reports errors through HandleError; its return alone is not a release witness. Run can return a primary error joined with an incomplete shutdown result, so inspect the returned error and retain the Runtime for required retry.

Backend and StreamBackend callers must assign an owner or close every successful accept/open result observed while draining. Route retirement closes no acquired descriptor; a terminal accept event can still carry one. Runtime performs its own connection retirement and lends callback identities without transferring descriptor ownership.

Do not reuse raw fds or release live request backing after a deadline. External goroutines may cancel the lifecycle context; the owner performs retirement. Middleware finalizers release their own state without running handlers or freeing kernel backing. HandleDisconnect, HandleClose and HandleStop have distinct notification boundaries.

An accepted cancellation pins its target’s request context until the owner consumes the cancellation reply and the target’s terminal completion. The payload can be released once host use and caller borrows end. A `Framed` or `ByteStream` connection whose target completes first keeps its fd open until its accepted cancellations settle. Return each loan or receipt after its final use, even if the connection has already closed. [Connection ownership](../refs/resource-ownership.md#ownership-laws)

Check both cancel/target completion orders, live listener accept and timer read cancellation, timeout followed by successful retry, callback reentry, stale tokens, descriptor reuse and exact-once finalization. Source and contract evidence: [Runtime](../../runtime.go), [StreamBackend](../../stream_backend.go), [resource ownership](../refs/resource-ownership.md), [liburing cancellation](https://man7.org/linux/man-pages/man3/io_uring_prep_cancel.3.html). Complete [verification](../verify.md) for the changed surface.
