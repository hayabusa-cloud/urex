# Multishot Stream

Use the [StreamBackend card](../surfaces/stream.md). The caller owns the route's resources and services its completions until terminal settlement.

1. Select a supported multishot operation and provision its required resources. ReceiveMultiShot requires provided-buffer selection and a nil Buf field; record each selected buffer's ownership/replenishment rule.
2. Subscribe and retain the complete RouteID. An unsuccessful subscription has no accepted route. Bound active subscriptions and supplied buffers.
3. Inspect both `HasValue` and `EventErr`. On a receive error, account for any selected buffer before handling the error. Keep the slot while `BufferMore` is true and recycle it once its kernel and application borrows end. Transfer or close every successful accept fd, including fd zero on a terminal event. Continue servicing the route while `More` is true.
4. Drive both serialized poll surfaces when one-shot work shares the ring. Distinguish an idle poll, foreign-queue pressure and a poll failure.
5. Choose who reads the cancel reply. A direct one-shot owner can use `SubmitCancel(id)` and match the returned token on `Backend.Poll`. If `takt.Loop` owns one-shot replies, submit `CancelExpr(id)` through that loop. Use `Cancel(id)` for an internally consumed reply. After sealing admission, retry `Drain()` while servicing both surfaces and handling late successes. A terminal route can leave acquired fds and selected buffers in the caller’s hands. [Shutdown](shutdown.md)

Check successful and error events with both liveness values, stale generations, cancel/target ordering, selected-buffer reuse and mixed-queue saturation. Do not substitute a one-shot loop for route lifetime tracking. See [source operations](../refs/operation-surface.md), [completion evidence](../refs/completion-routing.md) and [verification](../verify.md).
