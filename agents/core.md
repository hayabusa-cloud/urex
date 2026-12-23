# Caller contracts

Choose [who drives the I/O](surfaces/INDEX.md). For each call, decide whether it accepted work, who acts next and when storage can be reused.

## Ownership

Serialize submission, polling and ring shutdown across adapters. Keep `Runtime` lifecycle calls and callbacks on its owning goroutine. `MultiIssuers` allows Go task migration. It does not synchronize backend state.

Keep backing storage reachable and address-stable during external use. To keep callback data, copy it or retain an explicit loan. A `Conn` in `HandleAccept` is borrowed. `Runtime` owns the fd.

Direct accept and open operations transfer fds to the caller, including fd zero. A [Unix socket receive](refs/resource-ownership.md#unix-socket-messages) can deliver several fds with zero payload bytes. Adopt or close every [acquired fd](refs/resource-ownership.md#acquired-results), even during cancellation or on a final stream event. If a continuation can be discarded, arrange for its owner to collect undelivered results.

## Admission and Outcomes

Before retrying, check which call returned `iox.ErrWouldBlock`. Use a nonempty destination for direct polls.

| Call or result | What to do next |
|---|---|
| `Backend.Submit` or `StreamBackend.Subscribe` fails | No token or route was accepted. Keep the operands if you plan to retry. |
| Direct `Poll(dst)` returns `(0, nil)` | Keep outstanding requests live. The call may have queued other results or consumed a stream cancellation reply. |
| Direct `Poll(dst)` returns `(0, iox.ErrWouldBlock)` on a shared ring | [Drain the other queue](refs/completion-routing.md#sharing-one-ring) before polling again. |
| `Completion.Err` is `iox.ErrWouldBlock` | This attempt ended. Account for progress and record the token of any new submission. `takt.Loop` retries its own suspensions. |
| `Runtime.Poll` returns `iox.ErrWouldBlock` | Finish the current callback on reentry. On an idle turn, wait for work or back off. |
| `Runtime.Send` returns `nil` or `iox.ErrWouldBlock` | The runtime accepted a copy. Keep polling without replaying the send. |
| `Runtime.Send` returns `ErrSendQueueFull` | Nothing was copied. [Save borrowed bytes](skills/retry-a-write.md#sending-from-a-handler) you need after callback return. If the payload exceeds `MaxPendingSendBytes`, split or reject it without waiting. Otherwise retry after `HandleWritten` on that connection and check the result. |
| `Framed.Borrow` or `ByteStream.Borrow` returns `iox.ErrWouldBlock` | No draft was issued. Retry the borrow when capacity returns. |
| `Framed.TrySend` or `ByteStream.TrySend` fails | Keep or return the valid sealed record. On `ErrNotConnected`, wait for the outbound connection to open before retrying. |
| `TrySend` succeeds on either profile | The runtime owns the record and retries submission. [Return the receipt](refs/resource-ownership.md#native-records-and-receipts) once both `Done` and `Released` are true, even on failure. |
| `Inbox.Take` yields a `Message` | The queue slot is free. Call `Return` after the last use of the message. |

For a stream event, inspect `HasValue` and `EventErr` independently. A receive error can carry a selected buffer. `More` says whether the route stays live. `Value.BufferMore` says whether the kernel can still use the selected buffer. [Stream recipe](recipes/stream.md)

Preserve the distinction between `nil`, `iox.ErrWouldBlock`, `iox.ErrMore` and failure. The `sess` transport admits only `nil` and would-block. Local write completion leaves acknowledgment to the peer protocol.

## Identity and Retirement

Match the entire one-shot batch to its owners before invoking callbacks that can submit. A new submission can reuse a token from later in the batch. Reject unknown or retired tokens. On a stream, check the generation too. The same `RouteID` can deliver the same fd number again after close. Distinguish individual acquisitions when checking copied reports for stale claims.

Stop admitting work and [drain accepted requests](recipes/shutdown.md). Keep operands live through target completion. An accepted cancellation pins the target’s request context until the owner consumes both replies. For `Framed` and `ByteStream`, `Runtime` also keeps the connection fd open through those replies. Release payload storage only after host use and caller borrows end. [Ownership laws](refs/resource-ownership.md#ownership-laws)

After `takt.Loop.Drain`, [reap outstanding native requests](surfaces/loop-backend.md#retirement) even when `Pending() == 0`. After `ErrDrainTimeout`, retry shutdown on the same owner.

## Bounds and Waiting

For each pending frame, keep its handle and identify what wakes it. If wakes coalesce, preserve enough state to revisit every due frame. [Finite workflow service](../spec/service.md#resuming-a-finite-workflow)

Bound payload bytes, queued items, routes and deferred input. Define how to reject or defer excess work. Leave room to submit cleanup and reap completions under pressure. Progress also requires kernel completions and the return of outstanding loans. Service both pollers serially on a shared ring.

Keep handlers nonblocking. `Runtime.Run` supplies a wait policy. With `Poll`, bound any spin, then wait for readiness or back off and reset on progress. Avoid repeated scheduler yields and sleeping under locks. Pause hints neither disable preemption nor establish deadlines.

## Composition and Evidence

Preserve middleware order, borrows and authority. Resolve fixed composition before serving and recheck changing conditions at use. Context snapshots confer no authority and do not refresh themselves. Protocol packages own wire semantics and recovery.

Compare costs with direct code under the same contract, copies, checks and cleanup. `LoopBackend` can box values and `Runtime.Send` copies payloads. Measure the full path, including any pooling or defunctionalization. [Verification](verify.md)

[Code rules](guide/code-rules.md) · [Ownership](refs/resource-ownership.md) · [Completion routing](refs/completion-routing.md) · [Composition](compose.md)
