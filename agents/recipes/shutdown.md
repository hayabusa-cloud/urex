# Cancellation and shutdown

Stop admitting new work. Keep servicing accepted requests after a deadline, a cancellation request or interpreter exit. Retain the fds and backing that live requests still use. [Identity and retirement](../core.md#identity-and-retirement)

## One-shot requests

1. Record each accepted target token. With `takt.Loop`, [track native submissions](../surfaces/loop-backend.md#retirement) before the loop can discard their continuations.
2. Let each target finish or submit a cancellation. Collect the target result and every accepted control reply in either order. A rejected cancellation adds no reply. An accepted one pins the target's request context until both settle.
3. Adopt or close each [acquired fd](../refs/resource-ownership.md#acquired-results), including late accepts, opens and fds received in Unix control data. Release payload storage when host use and caller borrows end. Close each fd after its requests settle. Stop the ring last.

The [runner example](../../examples/runner/README.md) keeps the target identities and collects unclaimed accept results after the loop drains. It uses an exclusive ring.

## Stream routes

Choose how to collect the cancellation reply. In every case, keep driving `StreamBackend.Poll` through the target's final event. Handle `HasValue` even when `More` is false.

| Call | Who reads the cancellation reply |
|---|---|
| `stream.Cancel(id)` | `StreamBackend.Poll` consumes it internally. Keep polling if the final event arrived first. |
| `stream.SubmitCancel(id)` | The direct owner matches the returned control token on `Backend.Poll`. |
| `stream.CancelExpr(id)` | Submit the expression to the `takt.Loop` that owns one-shot replies and drive `Loop.Poll`. An already retired nonzero route resumes with `-ENOENT`. |

After stopping new subscriptions, call `stream.Drain()`, including after `takt.SubscriptionLoop.Drain`. It never polls. On `iox.ErrWouldBlock`, [service both pollers](../refs/completion-routing.md#sharing-one-ring), process all results and retry. A cancellation error leaves the live route available for retry.

A `nil` result means all stream routes and shared token-addressed controls have settled. Settle ordinary one-shot and raw operations separately. Account for all acquired fds and selected buffers before stopping the ring. [Cancellation cases](../../direct_drain_test.go)

## Runtime

Keep lifecycle calls on the owning goroutine. Other goroutines can cancel the lifecycle context. `Runtime` drains connection, listener and timer requests before closing their fds. For `Framed` and `ByteStream` connections, it also waits for accepted cancellation replies. Return loans and receipts even after close.

- Call `Shutdown` for an explicit result. `Stop` reports errors through `HandleError` and can return while shutdown is incomplete.
- During dispatch, `Shutdown` requests a stop and returns `iox.ErrWouldBlock`. Let callbacks return. Caller-driven `Poll` advances at most one drain round per call. Service wakes and return held resources between turns. A successful final poll returns `nil`, then the next returns `ErrClosed`. Calling `Shutdown` directly takes over the bounded drain.
- On `ErrDrainTimeout`, retain the runtime and retry `Shutdown` or `Stop` on the same goroutine. Use `errors.Is` to check the result of `Run`, which can join a primary error with an incomplete shutdown.
- For `Driver` and `Datagrams`, stop admission, finish required cleanup and return transport capabilities. Protocol or storage obligations can survive driver stop or UDP socket close.

Middleware finalizers release their own state without running handlers or freeing kernel backing. Check the separate timing of [`HandleDisconnect`, `HandleClose` and `HandleStop`](../refs/resource-ownership.md#observable-boundaries).

## Verify

Test both completion orders, listener accept and timer read cancellation, timeout followed by successful retry, callback reentry, stale tokens, fd reuse and exact-once finalization. [Runtime](../../runtime.go) · [StreamBackend](../../stream_backend.go) · [Resource ownership](../refs/resource-ownership.md) · [liburing cancellation](https://man7.org/linux/man-pages/man3/io_uring_prep_cancel.3.html) · [Verification](../verify.md)
