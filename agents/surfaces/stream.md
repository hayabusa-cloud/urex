# StreamBackend

## Use When

Choose route-indexed multishot accept or receive. `StreamBackend` implements `takt.SubscriptionBackend[*StreamBackend, CQEResult]`. Its `Backend()` exposes one-shot work on the same ring.

## Owns

The backend owns route and generation tables plus bounded completion queues. The caller owns polling, ring lifetime and resources used by active operations. Serialize Subscribe, Poll, Cancel and shared Backend operations on one owner. When both surfaces are used, service both queues.

## Admission

`Subscribe(op)` accepts supported multishot operations and returns a `takt.RouteID` containing token and generation. An error returns no live route. `ReceiveMultiShotOp.Buf` must be nil: configure the provided-buffer facility required by that operation rather than supplying an ordinary receive slice.

## Observations

`More` controls route liveness. `HasValue` qualifies `Value` and `EventErr` carries the event’s error. A receive error with a selected buffer sets both `HasValue` and `EventErr`. Use `Value.BufGroup` and `Value.BufID` to locate the slot. While `Value.BufferMore` is true, the kernel can use it again. A route error may coexist with `More=true`. Poll-level errors return no ready events.

Every successful accept event creates a caller-owned fd in `Value.Res`, including zero. Process it even when `More=false` or cancellation has been requested. Ending the route does not close previously accepted descriptors. Selected-buffer metadata grants no independent payload copy; follow the buffer's ownership contract.

Unknown routes are skipped. Generation identity prevents a retired route handle from canceling a replacement. Queued events are returned before another ring wait; bounded foreign queues can require service through the other poll surface.

## Retirement

`Cancel(id)` requests cancellation. The route ends at its event with `More=false`. If that event arrives first, continue driving `Poll` so it can consume the cancellation completion internally and release the target token for reuse. A direct one-shot owner uses `SubmitCancel(id)` and matches the returned token. When a `takt.Loop` owns one-shot replies, submit `CancelExpr(id)` to the loop and receive its signed result there. After sealing admission, `Drain()` retries unserved routes and returns nil when every stream terminal and shared token-addressed control has been consumed. Service both pollers on `iox.ErrWouldBlock` and settle independent one-shots and raw work separately. Selected-buffer reuse still requires the corresponding buffer-release evidence, including partial consumption. Apply [shutdown](../recipes/shutdown.md) before releasing target backing, fds or the ring.

## Costs

Successful results carry `CQEResult` by value. Route-table growth, generation storage, queue provisioning and provided-buffer management remain real costs; zero-allocation completion decoding does not cover initial subscription or arbitrary growth.

## Sources

[stream_backend.go](../../stream_backend.go), [operation.go](../../operation.go), [completion routing](../refs/completion-routing.md), [stream recipe](../recipes/stream.md).
