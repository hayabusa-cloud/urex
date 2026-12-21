# Contract Core

These contracts apply to every [execution surface](surfaces/INDEX.md); each card supplies its additional duties.

## Ownership

Serialize submission, polling and ring lifecycle, including shared adapters. Runtime lifecycle and callbacks stay on its owning goroutine. `MultiIssuers` accommodates Go task migration without making backend state concurrent.

Name the owner, transfer point and release evidence for every fd, buffer, token, route, endpoint and suspension. Keep typed backing reachable throughout external use. Retaining callback data requires a copy or explicit transfer; borrowed fd identities confer no ownership.

Successful `Backend` accept/open results and each `StreamBackend` accept event with `HasValue` give the caller an fd, including fd zero. Transfer or close each acquired fd exactly once, even when `More` is false or cancellation is pending. A binding that can abandon delivery must arrange to collect and dispose of undelivered successes. In `HandleAccept`, Runtime owns the fd and the handler borrows its `Conn`. See [acquired results by surface](refs/resource-ownership.md#acquired-results).

## Admission and Outcomes

Keep admission, progress, completion and release separate. Interpret errors under the operation's acceptance contract.

| Observation | Required action |
|-------------|-----------------|
| Backend Submit / StreamBackend Subscribe error | No accepted token/route; retain operands and follow retry/failure policy. |
| Runtime.Send returns nil | Copied send accepted; completion is asynchronous. |
| Runtime.Send returns `iox.ErrWouldBlock` under submission pressure | Copy accepted. Drive Runtime. Never replay the logical send. |
| Runtime.Send returns `ErrSendQueueFull` | Rejected before copying. A payload within the byte limit can be retried after HandleWritten. A larger payload can never fit. |
| `Framed.Borrow` or `ByteStream.Borrow` returns `iox.ErrWouldBlock` | No draft was issued. [Retry the borrow](skills/retry-a-write.md) when capacity permits. |
| `Framed.TrySend` or `ByteStream.TrySend` succeeds | The runtime owns the record and retries kernel submission as needed. Return the receipt once `Done` and `Released` are both true. |
| `Framed.TrySend` or `ByteStream.TrySend` returns an error | A valid sealed record stays with the caller. On `ErrNotConnected`, retry after the outbound connection opens or return the record. |
| Inbox.Take returns a Message | Queue position freed; Message ownership and backing remain until Return. |
| One-shot completion carries `iox.ErrWouldBlock` | The attempt ended. A direct caller can resubmit, and `takt.Loop` retries its suspension. Use the token returned by the new submission. |
| Stream event has `More == true` | Route remains live independently of `HasValue` and `EventErr`. |

Preserve `nil`, `iox.ErrWouldBlock`, `iox.ErrMore` and failure. `StreamCompletion.EventErr` describes the event. `CQEResult.BufferMore` describes selected-buffer use. Only `StreamCompletion.More` determines route liveness. The `sess` transport admits only nil/would-block.

For a framed send, `Done` fixes `Err`. At that point `Written` counts locally observed payload bytes, excluding the header, and can still increase until `Released`. A peer application acknowledges delivery through its protocol.

## Identity and Retirement

Route by token and stream generation. Reject unknown or retired tokens. A live `RouteID` can report the same fd number in two successive acquisitions if the first fd was closed. Process each report once. A binding that accepts copied reports and promises to reject stale claims must distinguish the individual acquisitions.

Stop admission, then cancel or drain the operations using a connection, listener or timer. Observe each target’s terminal completion before closing its fd. For a `Framed` or `ByteStream` connection, Runtime also waits for every accepted cancellation reply for that fd. An outstanding cancellation pins its target’s request context. Payload backing stays live until host use and caller borrows end. [Ownership laws](refs/resource-ownership.md#ownership-laws)

Settle the identity of an ordinary terminal completion before its callbacks. `takt.Loop.Drain` can leave `Pending() == 0` while a native request is still live, so its owner must continue polling. After `ErrDrainTimeout`, retry shutdown on the same owner.

## Bounds and Waiting

For every pending frame, identify the retained handle, what can unblock its next operation, and how the owner will revisit it. A coalescing wake needs enough saved information to find every frame due for service. [Finite workflow service](../spec/service.md#resuming-a-finite-workflow)

Bound payload bytes, queued items, routes and deferred input. Define how each queue rejects or defers excess work and how the owner can still submit cleanup and reap completions under saturation. Progress also depends on kernel completion and return of outstanding loans. Service both poll surfaces serially when one-shot and stream work share a ring.

Keep handlers nonblocking. Balance CPU efficiency and tail latency: bounded pause, then readiness or adaptive backoff; reset on progress. Avoid unbounded polling, repeated scheduler yields and sleeping under locks. Pause hints neither disable preemption nor establish deadlines. Runtime.Run supplies a wait policy; Poll does not.

## Composition and Evidence

Preserve middleware order, borrows and authority. Resolve fixed composition before execution where justified; retain checks on changing inputs. Protocol packages own wire semantics and recovery. Context snapshots neither grant authority nor refresh themselves.

Compare with direct code under the same contract, copies, checks and cleanup. `LoopBackend` can box values; `Runtime.Send` copies payloads. Defunctionalization or pooling alone proves no cost theorem. Follow [verification](verify.md).

Detailed contracts: [code rules](guide/code-rules.md), [ownership](refs/resource-ownership.md), [completion routing](refs/completion-routing.md), [composition](compose.md).
