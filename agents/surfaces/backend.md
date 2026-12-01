# Backend

## Use When

Choose typed one-shot I/O when the caller owns the polling loop and resource lifetimes. `Backend` is not a synchronous `takt.Dispatcher`; accepted operations round-trip through io_uring. Use [StreamBackend](stream.md) for multishot operations and [LoopBackend](loop-backend.md) for the general interpreter.

## Owns

Backend owns its completion slab and internal queues. The caller serializes Submit, Poll and ring lifecycle, keeps operation operands valid through terminal completion, and owns `Ring().Stop`. `NewBackend` creates and starts the ring; it forces successful-completion notification and `MultiIssuers` for task migration.

## Admission

`Submit(op)` returns the kernel user_data token on success. An error returns no accepted token. Unsupported multishot operations are rejected. `CancelOp.Target` and `PollRemoveOp.Target` identify the original submission token, not its fd.

## Observations

`Poll([]Completion)` returns typed `CQEResult` values, including raw negative results and selected-buffer evidence. Scalar metadata survives slab reuse; copying it does not copy payloads or duplicate resource ownership. Interpret `Completion.Err` separately. An idle poll returns `(0,nil)`; a poll error returns no ready completions. Queued completions precede a new ring wait.

For successful `AcceptOp` or `OpenAtOp`, `Value.Res` is a caller-owned fd, including fd zero. Consume or close it under the [acquired-result contract](../refs/resource-ownership.md#acquired-results); request retirement does not close it.

When obtained through `StreamBackend.Backend`, drive both poll surfaces serially. A poll-level `ErrWouldBlock` may mean the other surface must drain its bounded queue. A completed one-shot EAGAIN result may retire its token; retry the logical operation with a fresh submission according to its progress contract.

## Retirement

Keep buffers, iovecs, registered-buffer tables and referenced storage valid until the corresponding target completes. Track the target and each accepted `CancelOp` or `PollRemoveOp` separately. The backend reuses the target's numeric token only after the owner polls all their terminal completions. Settle requests before closing their fds or stopping the owned ring. [Shutdown recipe](../recipes/shutdown.md)

## Costs

Native completion values avoid result boxing. Ring, slabs and queue construction are setup costs. Operand escapes, operation-interface conversion, mixed queues and the complete caller loop need their own measurements; the typed result is not a whole-path zero-cost proof.

Offset zero passes no `uring` option, avoiding option-record allocation, though `Backend.Submit` still boxes the larger operation value. A nonzero `ReadOp` offset uses `uring.WithOffset` and incurs one option-record allocation inside `uring` on the measured backend path. [File positions](../refs/operation-surface.md#file-positions)

The first built-in cancellation or poll removal provisions one private request context. Further concurrent controls can use ordinary contexts. A full submission queue can still refuse either kind. The first token-targeted control allocates a table shared by both poll surfaces. Each distinct target has one entry while controls naming it are outstanding.

## Sources

[backend.go](../../backend.go), [result.go](../../result.go), [operation carriers](../refs/operation-surface.md), [completion routing](../refs/completion-routing.md), [request recipe](../recipes/request.md).
