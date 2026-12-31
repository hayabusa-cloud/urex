# Retry a write

Check which [output API](../surfaces/runtime.md#admission) accepted the bytes. Handlers use `Runtime.Send`. With `ByteStream` or `Framed`, use `TrySend` because `Runtime.Send` returns `ErrFramedOnly`.

## Sending from a handler

On `nil` or `iox.ErrWouldBlock` from `Runtime.Send`, the runtime owns a copy. Let `Poll` retry submission as needed while the connection stays open. The [effect handler](../../effhandler.go) waits for `HandleWritten` in both cases. Handle connection failure separately.

If you adapt `Runtime.Send` to `takt.AdvanceSuspension`, treat both results as acceptance. Forwarding `iox.ErrWouldBlock` leaves the suspension pending. Dispatching it again can duplicate the reply.

On [`ErrSendQueueFull`](../../runtime.go), the call copied nothing. Save a bounded copy of any borrowed bytes you need after `HandleData` returns.

- If the payload exceeds `MaxPendingSendBytes`, waiting cannot make it fit. Split it if the protocol allows, or reject it.
- If the payload fits the limit, retry after `HandleWritten` for an earlier send on that connection. Check the result again.

In the [send queue test](../../runtime_internal_test.go), the limit is four bytes. Sending `abcde` on an empty queue leaves no callback to wait for. Send `abcd` immediately. If sending `e` returns `ErrSendQueueFull`, retry only `e` when `HandleWritten` reports four bytes.

## Dispatching a guarded write

1. Keep the computed reply in the [pending write](../../examples/guarded-runtime/reply.go). Before each attempt, read `Policy.Local` and pair the grant and suspension with `step.Observe`, then call `view.PendingIf`. Discard it if the endpoint is gone or permission was revoked.
2. Dispatch with `takt.AdvanceSuspension`. If `ByteStream.Borrow` returns `iox.ErrWouldBlock`, keep the original suspension. When capacity returns, repeat step 1 with the current grant.
3. Fill the draft and call `Commit`, or abandon it with `Abort`. If `TrySend` rejects the record, return it or keep it for a permitted retry. Acceptance transfers the record and resumes the operation with a receipt.
4. Even if the caller cancels, keep polling and observing the receipt. Once `Done` and `Released` are true, check `Err` and `Written`, then call `Receipt.Return` once, including on failure.

## Check both decisions

The [loopback tests](../../examples/guarded-runtime/reply_test.go) check suspension identity on refusal, permission on retry and receipt return after interruption. [Run the checks](../../examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)
