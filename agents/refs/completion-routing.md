# Completion Routing

Sources: io_uring CQE `user_data`, `code.hybscloud.com/takt` loop and stream completion semantics, `code.hybscloud.com/uring` wait and CQ-overflow semantics, and `urex` backend route handling.

Keep the token and its route until the completion is processed. Check the generation on a stream route. Retain a descriptor while any request submitted against it is still live.

Runtime looks up `CQE.user_data` and saves its route before dispatch. An unknown or retired token has no dispatch target. A direct `Backend.Poll` caller can receive several terminal completions at once. If callbacks can submit work, match the entire batch to its request owners before invoking the first callback. Its next submission can reuse the numeric token of a later completion in the batch. [Backend polling](../../backend.go) · [Batch token reuse](../../completion_queue_internal_test.go)

## Sharing one ring

Each extended SQE identifies its owner. `Backend.Poll` delivers one-shot results, including the token returned by `SubmitCancel`. `StreamBackend.Poll` delivers stream events and consumes acknowledgments for `Cancel` internally. Each poller queues the other’s completions in preallocated storage. When that queue fills, its owner must free a slot before the first poller can read the ring again.

Drive both methods serially on the owning event-loop goroutine. A poller exhausts its own pending queue before it can fetch entries for the other. The two FIFOs therefore share one array of `MaxCompletions` slots. A full foreign queue reports poll-level backpressure through `ErrWouldBlock`.

## Waiting for completions

An empty destination returns `(0, nil)`. For a nonempty destination, return any queued output before waiting. If a full foreign queue prevents further reads, return `(0, ErrWouldBlock)`. Otherwise wait when ring capacity permits. If that wait reports a non-idle error, return `(0, err)` on that call.

Both pollers can return `(0, nil)` with a nonempty destination. The ring may be idle, the call may have queued completions for the other poller, or the stream poller may have consumed a cancellation acknowledgment. Keep servicing outstanding requests across an empty result. Delivering queued output first preserves one-time errors such as `uring.ErrCQOverflow` for the call that observes them.

## Descriptor and token reuse

A stream route uses a token and generation. A runtime route pairs its token with the recorded operation kind and fd. The fd number is reusable only after every target has settled and synchronous close has completed.

Keep a live target route until its terminal CQE. The cancellation and target CQEs can arrive in either order. A late cancellation cannot recreate the target route.

Runtime records the accepted cancel token on the target route and the target token on the cancel route. A terminal target hands its context to the control only if those identities still match in both directions. If the control completed first, its numeric token can already name another request. A repeated cancel of the original live target still observes its earlier admission. [Runtime token reuse regression](../../cancel_identity_internal_test.go)

On the public poll surfaces, a terminal target event can be delivered while its numeric token is still reserved. Each accepted `CancelOp`, `PollRemoveOp` or route-scoped `Cancel` borrows that identity until its own terminal CQE is consumed. A generation-checked `SubmitCancel` creates the same borrow and reports its own token on `Backend.Poll`. On a sealed backend, `StreamBackend.Drain` observes the conjunction of an empty stream route table and an empty control ledger. A refused submission adds no borrow. A CQE queued for the other poll surface retains its borrow until that surface processes it.

## Retrying an operation

Retrying one-shot work requires another submission by the caller or runner. Associate its returned token with that attempt, even if its numeric value matches the previous token. For a stream, `StreamCompletion.More` determines whether the existing route remains live.

Any `EventErr`, including `iox.ErrWouldBlock` or another payload error, can coexist with `StreamCompletion.More=true`; the route stays live because of `More`, not because of the error class. Payload error evidence is not the outer `fail(error)` control constructor.

## Completion values

A native one-shot result is a `CQEResult` with raw `Res`, including negative results. `LoopBackend` returns an ordinary result as signed `int32` and a selected buffer as `CQEResult` with `BufID`, `BufGroup` and `BufferMore`. A stream completion carries a value when `res >= 0` or the kernel selected a buffer. Its operation error is in `StreamCompletion.EventErr`.

`StreamCompletion.More` remains route-liveness evidence. `BufferMore` is provided-buffer partial-consumption evidence and does not keep the operation route live.

## Canceling a poll

Use the token returned by `Backend.Submit(PollAddOp)` as `Target`. `CancelOp` cancels by `user_data`. `PollRemoveOp` invokes `PollUpdate` with the old token and zero values for the new `user_data`, events and flags. Cancellation by descriptor belongs to `uring.AsyncCancelFD`.
