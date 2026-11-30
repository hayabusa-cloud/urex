# Native messages and workflows

Choose input delivery when configuring `Framed` on the [Runtime](../surfaces/runtime.md). Provision input backing, output and receipt slots, and enough control capacity to retire outstanding work under pressure. [Capacity](../../docs/native.md#capacity)

| Input mode | What the caller owns |
|------------|----------------------|
| Chunk callback | Use the bytes during the callback. To keep a nonempty chunk, call `Retain` during that callback and return the resulting loan after its last use. |
| Whole messages (`Messages` enabled) | Before consuming the first header byte, the runtime reserves a queue position, outstanding-message slot, and metadata. `Inbox.Take` frees the queue position. End byte borrows and call `Message.Return` to release the remaining charge and backing. |

Clean EOF lets the caller drain queued messages. `Abort` or `End(Input)` discards queued input and preserves messages the caller has taken. A canceled receive holds its target buffer until the kernel settles the receive. [Input and termination](../../docs/native.md#whole-message-input)

For output, `Borrow` reserves capacity, `Commit` seals the draft, and a successful `TrySend` transfers the record. Keep the receipt until both `Done` and `Released` are true, then return it. [Framed output](../../docs/native.md#output)

For a [generated workflow](../../examples/workflow/README.md), keep one frame per endpoint. On `ErrMore` schedule another owner turn. On `ErrWouldBlock` retain the frame and identify what can make the next operation eligible. Visit each live frame once per bounded round and combine host polling with deadline-aware backoff. Dispatch, delivery, and resume guards can stop ordinary work. The owner must still return held messages and receipts. [Service by operation](../../spec/service.md#resuming-a-finite-workflow)

Exercise fragmented input, a full inbox versus a consumer-held message, partial-header expiry, a guard change while waiting for capacity, an accepted send during abort, and a return after shutdown. When exporting [observations](../../docs/observations.md), saturate the output queue and check that cleanup still finishes. [Finite checks](../../spec/README.md) · [Proofs](../../proofs/README.md) · [Direct comparison](../../docs/performance.md)
