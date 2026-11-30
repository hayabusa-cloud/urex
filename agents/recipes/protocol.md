# Protocol or peer

Choose a transport on the [Runtime owner](../surfaces/runtime.md). The protocol supplies framing where needed, wire meaning, acknowledgment, recovery, and any rule for suppressing duplicates.

| Protocol needs | Use | First owner action |
|----------------|-----|--------------------|
| Ordered TCP bytes with protocol-defined framing | [ByteStream](../../docs/transports.md#raw-streams) | Initialize provisioned state in `OnOpen` and wake a driver if needed. Accept/connect notifications are optional. Parse partial and coalesced input with a finite bound. |
| Complete length-prefixed messages | [Framed and Inbox](native.md) | Set message and backing limits before acquiring input. Return each taken message after its final use. |
| Addressed UDP packets with protocol-controlled retries | [Datagrams in attempt mode](../../docs/transports.md#explicit-attempts) | Enable `DatagramOptions.Attempts` and configure `OnWritable` if the producer will park. A successful `TrySubmit` transfers the sealed packet to a `PacketAttempt`. |
| Bounded protocol service on the same owner | [Driver](../../docs/transports.md#bounded-protocol-service) | Wake for available work or request a deadline. Recheck the protocol guard in the step that can act. |

If `TrySubmit` returns `ErrWouldBlock`, the caller still owns the sealed packet. Register `WaitWritable(PacketWaitSubmit)` and park only after registration succeeds. Retry when `OnWritable` reports nil. Capacity can change before the retry. If `Borrow` exhausted the packet records, use `PacketWaitStorage`. [Producer waits](../../datagram_attempt.go)

An accepted attempt can also report `ErrWouldBlock` when its target completes with `EAGAIN`. Once `Released` is true, inspect `Written` and `TargetErr`, including after cancellation. Call `Return` to free the slot or `Recover` to regain the sealed packet. Recheck path and protocol eligibility before retransmitting. [Packet ownership](../notes/decisions.md#when-can-send-storage-be-reused)

For a peer workflow, specify the local actions and their duals. Use `sess` for endpoint exchanges, `kont` for suspensions, and `cove` for the guard on the action that will actually run. Supply the wire mapping and own any data retained across callbacks. A connection-scoped effect can use the ambient connection. Dial and accept need an interpreter that owns acquisition. [Composition](../compose.md) · [Client duality](../guide/client-duality.md)

Check an empty message, partial and coalesced input, oversized input, guard revocation, peer disconnect, and shutdown with an operation in flight. The [effect](../../examples/effect-protocol/main.go) and [session](../../examples/session-workflow/main.go) examples show how the handlers are constructed.
