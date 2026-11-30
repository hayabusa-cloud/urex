# Ownership decisions

## Who retries a send?

`Runtime.Send` can accept a copy of the payload before an io_uring submission slot is available. If it returns `iox.ErrWouldBlock` under submission pressure, let the runtime’s poll loop submit the copy. Calling `Send` again can queue the same bytes twice. `ErrSendQueueFull` rejects the payload before copying. [Send admission](../core.md#admission-and-outcomes)

`Framed.Borrow` reserves output capacity. If it returns `iox.ErrWouldBlock`, the caller has acquired no draft. A successful `Framed.TrySend` transfers the sealed record even when kernel submission must wait. If the outbound connection is still pending, `TrySend` returns `ErrNotConnected`. The caller can retry with the same record after the connection opens, or return it. [Framed output](../../docs/native.md#output)

## When can send storage be reused?

A framed receipt can report `Done` while the kernel still holds the buffer. `Done` fixes `Err`. A late completion can still increase `Written`, which counts only payload bytes. Even a zero count can accompany a partial or complete header write. `Released` frees the payload blocks for reuse. Once both flags are true, call `Receipt.Return` to free the receipt slot and its reservation. [Framed output](../../docs/native.md#output)

A UDP send can complete after cancellation. Once `Released` is true, inspect `Written` and `TargetErr`. Call `PacketAttempt.Return` to free the slot or `PacketAttempt.Recover` to regain the sealed packet. Retransmission also depends on the protocol’s rules for handling duplicates. [Explicit packet attempts](../../docs/transports.md#explicit-attempts)

## Why does connection cleanup run separately?

A router or middleware can suppress `HandleDisconnect`, and the operating system can reuse the descriptor for another connection. When close begins, `Runtime` calls each registered `ConnFinalizer` once so it can retire the original connection’s state. Active callbacks keep their borrowed views until they return. Each outstanding request keeps its backing until the owner consumes its terminal completion. [Finalizer contract](../../runtime_bind.go) · [Resource lifetimes](../refs/resource-ownership.md#observable-boundaries)
