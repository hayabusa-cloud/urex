# Backend

## Use When

Use [one-shot requests](../recipes/request.md) when you own the polling loop and want typed results. `Backend` submits to `io_uring` and does not implement synchronous `takt.Dispatcher`. For multishot operations use [StreamBackend](stream.md). For continuations use [LoopBackend](loop-backend.md).

## Owns

`NewBackend` starts the ring, enables successful completion notifications and sets `MultiIssuers` for task migration. The backend owns its completion slab and queues. You serialize `Submit`, `Poll` and `Ring().Stop` and keep the operands live.

## Admission

A successful `Submit(op)` returns the kernel `user_data` token. Use that token as `CancelOp.Target` or `PollRemoveOp.Target`. An error leaves no accepted request. `Submit` rejects multishot operations.

## Observations

Call `n, err := b.Poll(dst)` with a nonempty `[]urex.Completion`. Match all `dst[:n]` to their owners before a callback can submit and reuse a token. Queued replies come first. A poll error returns no ready completions.

- Inspect `Completion.Err` separately from `Value.Res`, which preserves negative results. Check `Value.HasBuffer` even on error. Copying the value preserves scalar metadata without copying payloads or duplicating ownership.
- Adopt or close each [acquired fd](../refs/resource-ownership.md#acquired-results). A successful `AcceptOp` or `OpenAtOp` returns the fd in `Value.Res`. A successful `ReceiveMsgOp` can deliver fds in [Unix control data](../refs/resource-ownership.md#unix-socket-messages) even with zero payload bytes.
- On completion-level `iox.ErrWouldBlock`, the attempt ended. To retry, submit again and record the returned token.
- On a [shared ring](../refs/completion-routing.md#sharing-one-ring), drive both pollers serially. `(0, nil)` can mean stream events were queued. `(0, iox.ErrWouldBlock)` means `StreamBackend.Poll` must drain its queue.

## Retirement

Keep buffers, iovecs, registered tables and referenced storage valid through target completion. The backend can reuse a target's token only after you collect its terminal reply and every accepted `CancelOp` or `PollRemoveOp` reply naming it. [Settle requests](../recipes/shutdown.md#one-shot-requests) before closing their fds or stopping the ring.

## Costs

Native completion values avoid result boxing. Ring, slabs and queue construction are setup costs. Operand escapes, operation-interface conversion, mixed queues and the complete caller loop need their own measurements; the typed result is not a whole-path zero-cost proof.

Offset zero passes no `uring` option, avoiding option-record allocation, though `Backend.Submit` still boxes the larger operation value. A nonzero `ReadOp` offset uses `uring.WithOffset` and incurs one option-record allocation inside `uring` on the measured backend path. [File positions](../refs/operation-surface.md#file-positions)

The first built-in cancellation or poll removal provisions one private request context. Further concurrent controls can use ordinary contexts. A full submission queue can still refuse either kind. The first token-targeted control allocates a table shared by both poll surfaces. Each distinct target has one entry while controls naming it are outstanding.

## Sources

[backend.go](../../backend.go), [result.go](../../result.go), [operation carriers](../refs/operation-surface.md), [completion routing](../refs/completion-routing.md), [request recipe](../recipes/request.md).
