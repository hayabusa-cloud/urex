# Exchange framed messages over TCP

Two TCP peers each send an empty message followed by a 16 KiB message, then close their write side. In the `framer.BinaryStream` format, the empty message is the byte `00` and the 16 KiB payload begins after the three-byte prefix `fe 40 00` (hex). The receiver can read both messages before it sees EOF. [Matching the wire format](../../docs/middleware/README.md#matching-the-wire-format)

Each peer registers 64 MiB of buffers. If both run under the same account, the [locked-memory limit](../../docs/performance.md#locked-memory) must cover 128 MiB of buffers plus both rings’ queues. For example, allow 160 MiB (163840 KiB) for the pair. In Bash, check the limit in both terminals with `ulimit -l`.

From the repository root, start the listener in one terminal.

```sh
go run ./examples/native-framed -listen 127.0.0.1:9000
```

Connect from a second terminal in the same directory.

```sh
go run ./examples/native-framed -connect 127.0.0.1:9000
```

Both programs print the following lines and exit. Each prints `InputChunk.Length` when `InputChunk.End` marks a complete message. The 16 KiB payload can arrive in several reads.

```text
received message length=0
received message length=16384
```

## How one record serves both sends

Each peer has one output record. It borrows storage with `Framed.Borrow`, commits the message length and passes the sealed record to `Framed.TrySend`. A second `Borrow` while that record is in use returns `ErrWouldBlock`. The first send remains accepted.

The receipt callback calls `Observe`. Once `Done` and `Released` both hold, it returns the receipt, checks the saved result and reuses the slot for the next send. After the second successful send it calls `End(endpoint, urex.Output)` and can still finish reading. [Example source](main.go) · [Sizing and lifetimes](../../docs/native.md)

## What the receiver can see after a failed send

Suppose the connection closes after `TrySend` accepted a record. The sender can observe the same final receipt in all three cases below. Both `Done` and `Released` are true, `Err` is `ErrClosed`, and `Written` is zero because it counts only payload bytes.

| What reached the receiver before EOF | What the receiver observes in chunk mode |
|---|---|
| None of the new frame | Input ends cleanly between frames. |
| The header for an empty message | One complete message with both `Begin` and `End` set, then clean EOF. |
| The header for a nonempty message, with no payload | `Begin` with the declared length, then `io.ErrUnexpectedEOF`. |

The receiver can also detect a truncated header. If the stream ends after `fe 40` of the three-byte prefix above, it reports `io.ErrUnexpectedEOF` before emitting `Begin` for that message.

Even for the same empty message, the first two rows of the table are possible. If repeating the message would repeat an application action, its protocol needs a way to tell whether that action took place. [Send results](../../docs/native.md#output) · [Wire-prefix tests](../../native_wire_prefix_test.go)
