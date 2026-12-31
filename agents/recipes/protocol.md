# Protocol or peer

Choose a transport on the [Runtime owner](../surfaces/runtime.md). The application protocol defines payload encoding, acknowledgment, recovery, and any rule for suppressing duplicates.

| Protocol needs | Use | First owner action |
|----------------|-----|--------------------|
| Ordered TCP bytes with protocol-defined framing | [ByteStream](../../docs/transports.md#raw-streams) | Initialize provisioned state in `OnOpen` and wake a driver if needed. Accept/connect notifications are optional. Parse partial and coalesced input with a finite bound. |
| Complete BinaryStream messages | [Framed and Inbox](native.md) | Use the BinaryStream length prefix on both peers. Set message and backing limits before acquiring input. Return each taken message after its final use. |
| Addressed UDP packets with FIFO sends and automatic retry on `EAGAIN` | [Queued Datagrams](#udp-sends) | Leave `Attempts` false. Successful `TrySend` transfers the packet to the host queue and returns a receipt. |
| Addressed UDP packets with protocol-controlled retries | [Datagrams in attempt mode](../../docs/transports.md#explicit-attempts) | Enable `DatagramOptions.Attempts` and configure `OnWritable` if the producer will park. A successful `TrySubmit` transfers the sealed packet to a `PacketAttempt`. |
| Bounded protocol service on the same owner | [Driver](../../docs/transports.md#bounded-protocol-service) | Wake for available work or request a deadline. Recheck the protocol guard in the step that can act. |

## UDP receives and replies

Each UDP host uses its own request context for a receive or a `POLLIN` wait. It can arm input while neighboring sockets are quiet and all ordinary contexts are busy. A receive needs a free input buffer and space in the shared submission queue. Set `DatagramOptions.Receives` to leave room for the next packet while the caller holds input loans. [Receive service](../../datagram_runtime.go) · [Host storage](../../datagram.go)

On a wildcard socket, `Info().Local` holds the incoming destination when `LocalKnown` is true. For a unicast reply to a broadcast or multicast packet, keep the peer and receiving interface and let the kernel select the source.

```go
info := view.Info()
reply := urex.DatagramPath{Peer: info.Peer, Interface: info.Interface}
```

Pass `reply` to `PacketDraft.Commit`. Set `Local` when the protocol requires a specific local unicast source usable on that interface. Choose `ECN` for the outgoing packet. [Packet metadata](../../datagram_metadata.go)

## UDP sends

On IPv4 and dual-stack UDP sockets, `PacketDraft.Commit` accepts either spelling of an IPv4 peer, such as `127.0.0.1:9000` or `[::ffff:127.0.0.1]:9000`. `Commit` returns `ErrInvalidParam` for an unsupported address family, such as an IPv4 peer on an IPv6-only socket, and leaves the draft writable. Source selection and routing can still fail at send time. [Path validation](../../datagram_metadata.go) · [Draft ownership](../../datagram.go)

In queued mode, each host reserves a separate transmit context for its FIFO head. After `EAGAIN`, the owner uses that context to wait for writability before retrying the packet. Explicit send attempts need an ordinary request context. [Datagram service](../../datagram_runtime.go) · [Attempt admission](../../datagram_attempt.go)

If `TrySubmit` returns `ErrWouldBlock`, the caller still owns the sealed packet. To park, register `WaitWritable(PacketWaitSubmit)` and suspend the producer once registration succeeds. Retry when `OnWritable` reports nil. Capacity can change before the retry. If `Borrow` exhausted the packet records, use `PacketWaitStorage`. [Producer waits](../../datagram_attempt.go)

An accepted attempt can also report `ErrWouldBlock` when its target completes with `EAGAIN`. Once `Released` is true, inspect `Written` and `TargetErr`, including after cancellation. Call `Return` to free the slot or `Recover` to regain the sealed packet. A producer running on a protocol event can recheck eligibility and call `TrySubmit` directly. Register a submission wait if the producer will park for writability. [Packet ownership](../notes/decisions.md#when-can-send-storage-be-reused)

## Peer workflows

Specify the local actions and their duals. Use `sess` for endpoint exchanges, `kont` for suspensions, and `cove` for the guard on the action that will actually run. Map actions to payloads and own any data retained across callbacks. A connection-scoped effect can use the ambient connection. Dial and accept need an interpreter that owns acquisition. [Composition](../compose.md) · [Client duality](../guide/client-duality.md)

For socket I/O, start with the [effect handler](../../examples/effect-protocol/main.go). Check an empty message, partial and coalesced input, oversized input, guard revocation, peer disconnect, and shutdown with an operation in flight.

For a [local session](../../examples/session-workflow/README.md), keep the original peer. After a peer send or a history update, call `WakeSession` on the owner. A successful wake gives the role a turn. Check the receive to learn whether a reply is ready.
