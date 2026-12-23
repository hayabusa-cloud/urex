# LoopBackend

## Use When

Choose `NewLoopBackend(b)` to run one-shot continuations through `takt.Loop`. Use [Backend](backend.md) directly for typed completions. A [StreamBackend](stream.md) owns multishot routes and delivers their events. Its `CancelExpr(id)` lets the one-shot loop observe a cancellation result.

For an `int32` result, construct `takt.NewLoop[*urex.LoopBackend, int32](adapter, capacity, options...)` with positive capacity. `Loop.SubmitExpr` and `Loop.Submit` can finish immediately or queue a suspension. On local `iox.ErrWouldBlock`, the computation has yet to run. Retry when the loop has capacity. `Loop.Poll` offers queued operations to the backend. The returned slice is borrowed. Copy results you need beyond the next `Poll`, `Run` or `Drain`.

`Loop.Drain` counts discarded continuations, including those awaiting submission. An accepted read can still write into its buffer afterward. [Retiring accepted reads](#retirement) · [Bounded runner example](../../examples/runner/README.md)

## Owns

The adapter owns a reusable polling slab and one slot for a local reply. The caller owns the `Backend` and ring. While the loop owns one-shot replies, let it be their sole reader. Before handing native polling to a direct reader, settle pending loop replies or explicitly transfer the native requests. A pending local reply can be collected only through its adapter.

## Admission

`LoopBackend.Submit` offers the operation to `Backend`. For a nonzero route already absent from its own stream, the adapter accepts the cancellation with token zero and queues a local `-ENOENT` reply. A zero route ID or a cancellation from another backend fails submission. The loop owns the accepted suspension. The caller keeps native operands valid and retires the ring.

## Observations

With a nonempty destination, `LoopBackend.Poll` delivers a queued local reply first. The next nonempty poll services the native backend before the adapter can accept another missing-route reply. [Missing-route test](../../direct_drain_test.go#L136)

For a native completion, the adapter puts the signed `int32` result or the selected-buffer `CQEResult` into `takt.Completion.Value`. Scalar metadata survives subsequent polls. A successful accept or open transfers a descriptor. For a successful `ReceiveMsgOp`, the scalar counts payload bytes. Keep the header to collect any [received descriptors](../refs/resource-ownership.md#unix-socket-messages) even if the loop exits early.

`takt.Loop` requeues a suspension on completion-level `iox.ErrWouldBlock` without passing that completion to its continuation. Choose direct `Backend.Poll` from the outset if the caller needs to inspect `Value.HasBuffer` on such a completion. The loop rejects completion-level `iox.ErrMore`. [Acquired results](../refs/resource-ownership.md#acquired-results) · [Multishot streams](stream.md)

A `ReceiveOp{FD: fd, Buf: nil}` continuation can receive selected-buffer metadata, scalar EOF, or a scalar failure. The expression below maps the two value types to one result when the loop resumes the continuation.

```go
type selectedReceive struct {
	urex.ReceiveOp
	kont.Phantom[any]
}

func receive(fd int32) kont.Expr[urex.CQEResult] {
	op := selectedReceive{ReceiveOp: urex.ReceiveOp{FD: fd}}
	return kont.ExprMap(kont.ExprPerform(op), func(v any) urex.CQEResult {
		if selected, ok := v.(urex.CQEResult); ok {
			return selected
		}
		return urex.CQEResult{Res: v.(int32)}
	})
}
```

## Retirement

If the loop can exit with reads outstanding, pass a caller-owned wrapper around `*urex.LoopBackend` to `takt.NewLoop`. The same owner keeps the buffers through ordinary polling, early disposal and loop errors.

- In `Submit`, reserve room for a read before offering it. On success, store the returned native token and the read’s buffer. A refused offer creates no native obligation. Keep its operands available until the loop retries or discards the suspension.
- In `Poll`, match the entire returned batch to those records before returning it to the loop. The target’s terminal completion ends that read attempt’s use of the buffer. Record each accepted retry as a separate attempt. Token zero identifies the adapter’s local missing-route reply.
- After `Loop.Drain`, continue servicing the outstanding records with one poller. An empty poll leaves them live. When handing off to direct `Backend.Poll`, transfer the records and match completions there. Release each buffer once its last use ends.

[One-slot read owner and handoff test](../../backend_test.go#L475) · [Shutdown recipe](../recipes/shutdown.md)

## Costs

Materializing arbitrary results as `kont.Resumed` can allocate one value box per completion. This is an explicit cost boundary outside native typed decoding. Compare against a direct implementation of the same continuation semantics; replacing the selected contract with a narrower benchmark does not establish zero overhead.

## Sources

[loop_backend.go](../../loop_backend.go), [backend.go](../../backend.go), [completion routing](../refs/completion-routing.md), [effect runners](../refs/effect-runners.md), [composition](../compose.md).
