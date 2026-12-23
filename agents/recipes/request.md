# Submit a one-shot request

Use [Backend](../surfaces/backend.md) for typed completions. With [LoopBackend](../surfaces/loop-backend.md), let `takt.Loop` read all one-shot replies.

## Submit and poll

1. Call `b, err := urex.NewBackend(urex.DefaultBackendOptions())` and check `err`. Bound in-flight requests and reuse a nonempty `[]urex.Completion` as `dst`.
2. Choose an [operation](../refs/operation-surface.md) and call `tok, err := b.Submit(op)`. Only on success, record `tok` with the operands. Keep buffers, iovecs, registered tables and their backing valid through target completion.
3. Call `n, err := b.Poll(dst)` and check `err`. Match every `c.Token` in `dst[:n]` to its request before invoking any handler. A handler can submit and reuse a token from later in the batch.
4. For each reply `c`, check `c.Err` and interpret the raw `c.Value.Res` by operation. Account for any selected buffer. Adopt or close every [acquired fd](../refs/resource-ownership.md#acquired-results), including fd zero and any fds in Unix control data.

## Decide what to retry

Check [where `iox.ErrWouldBlock` came from](../core.md#admission-and-outcomes).

- From `Submit`, wait for capacity before offering the request again.
- From `Poll` on a [shared ring](../refs/completion-routing.md#sharing-one-ring), drive `StreamBackend.Poll`. Even `(0, nil)` can mean stream events were queued. Wait or back off if both queues are idle.
- From `c.Err`, the attempt ended. To retry, submit again and record the returned token even if its number repeats.

## Cancel and finish

To cancel a live target, submit `urex.CancelOp{Target: tok}`. Collect the target result even if cancellation fails. An accepted cancellation has its own token. Either reply can arrive first. Follow [shutdown](shutdown.md#one-shot-requests) on every exit path.

Use `TimeoutOp` for elapsed time. A [linked read deadline](../refs/operation-surface.md#deadlines) requires a raw ring. Separate `Backend.Submit` calls cannot form the pair. [Timer and pair tests](../../deadline_test.go)

Run `go run ./examples/temporal-completion` on Linux. The [example](../../examples/temporal-completion/main.go) prints `drained: {true true}` when `tempo` has observed both replies. The first flag tracks the timeout and the second tracks its cancellation.

Check submission pressure, partial progress, raw kernel errors, both cancellation orders, stale tokens and resource release in the [Backend tests](../../backend_test.go#L89). For a shared ring, check both queues drain. Measure first-use and warmed costs separately under [verification](../verify.md).
