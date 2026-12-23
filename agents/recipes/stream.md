# Process a multishot stream

Use [StreamBackend](../surfaces/stream.md) for repeated accepts or receives. Bound active subscriptions and supplied buffers.

1. Choose `urex.AcceptMultiShotOp` or `urex.ReceiveMultiShotOp`. For receives, configure provided buffers and leave `Buf` nil.
2. Call `id, err := stream.Subscribe(op)`. On success, keep the full `takt.RouteID`, including its generation. An error leaves no route to cancel.
3. Call `n, err := stream.Poll(dst)` with a nonempty `[]takt.StreamCompletion[urex.CQEResult]`. Process each event in `dst[:n]` by `ID`. On a [shared ring](../refs/completion-routing.md#sharing-one-ring), service both pollers serially. If `err` is `iox.ErrWouldBlock`, drain the one-shot queue.
4. Check `HasValue` and `EventErr` independently. A failed receive can still select a buffer. Keep that slot until `BufferMore` is false and all borrows end. Adopt or close each successful accept fd, including fd zero.
5. Check `More` after handling the event. Keep polling the same route while true, even on error. A final event can still leave fds or buffers in your hands.

To stop, [choose who reads the cancellation reply](shutdown.md#stream-routes). Stop new subscriptions before calling `Drain`. Keep servicing both queues while it returns `iox.ErrWouldBlock`.

Check final and continuing events with and without errors, stale generations, both cancellation orders, selected-buffer reuse and [full shared queues](../../completion_queue_internal_test.go#L141). [Operations](../refs/operation-surface.md) · [Completion routing](../refs/completion-routing.md) · [Verification](../verify.md)
