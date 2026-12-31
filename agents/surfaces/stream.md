# StreamBackend

## Use When

Choose route-indexed multishot accept or receive. `StreamBackend` implements `takt.SubscriptionBackend[*StreamBackend, CQEResult]`. Its `Backend()` exposes one-shot work on the same ring.

## Owns

The backend owns route and generation tables plus bounded completion queues. The caller owns polling, ring lifetime and resources used by active operations. Serialize `Subscribe`, `Poll`, `Cancel` and shared `Backend` operations on one owner. Service both queues on a shared ring.

## Admission

`Subscribe(op)` accepts `AcceptMultiShotOp` or `ReceiveMultiShotOp` and returns a `takt.RouteID` containing token and generation. An error leaves no live route. For receives, configure a provided buffer ring before subscribing.

## Observations

`Poll` skips unknown routes and returns queued events before another ring wait. A poll error returns no ready events. On a [shared ring](../refs/completion-routing.md#sharing-one-ring), `(0, nil)` can mean one-shot replies were queued or a cancellation reply was consumed. On `(0, iox.ErrWouldBlock)`, service the one-shot queue.

| Field | Caller action |
|---|---|
| `HasValue` | Inspect `Value` when set. Adopt or close each successful accept fd in `Value.Res`, including fd zero on a final event. |
| `EventErr` | Handle the error independently. A receive error can also deliver a selected buffer. |
| `Value.HasBuffer` | Locate the slot by `BufGroup` and `BufID`. Keep it while `BufferMore` is true or any borrower still uses it. Copying the metadata leaves the payload in place. |
| `More` | Keep servicing the route while true, even after an error. When false, retire the route after processing this event. |

## Retirement

Use the complete `RouteID` so a stale handle cannot cancel a replacement. [Choose who reads the cancel reply](../recipes/shutdown.md#stream-routes) with `Cancel`, `SubmitCancel` or `CancelExpr`. Keep collecting late results. Ending a route leaves acquired fds and selected buffers with you.

Stop new subscriptions before calling `Drain`. On `iox.ErrWouldBlock`, service both pollers and retry. A `nil` result means all stream routes and shared token-addressed controls have settled. Settle independent one-shots and raw work before releasing the ring.

## Costs

Successful results carry `CQEResult` by value. Route-table growth, generation storage, queue provisioning and provided-buffer management remain real costs; zero-allocation completion decoding does not cover initial subscription or arbitrary growth.

## Sources

[stream_backend.go](../../stream_backend.go), [operation.go](../../operation.go), [completion routing](../refs/completion-routing.md), [stream recipe](../recipes/stream.md).
