# Operation Surface

Choose the operation by who owns the request. `Backend` submits one-shot requests, `StreamBackend` subscribes to repeated events, and a connection handler interprets effects on its own connection. [Backend operations](../../operation.go) · [Message operations](../../operation_msg.go) · [Connection effects](../../effects.go)

## One-shot operations

| Request family | One-shot operations |
|---|---|
| Descriptor and socket lifecycle | `AcceptOp`, `ConnectOp`, `BindOp`, `ListenOp`, `ShutdownOp`, `CloseOp` |
| Socket data | `ReceiveOp`, `SendOp`, `ReceiveMsgOp`, `SendMsgOp` |
| File and buffer I/O | `OpenAtOp`, `ReadOp`, `WriteOp`, `ReadVOp`, `WriteVOp`, `ReadFixedOp`, `WriteFixedOp`, `SyncOp` |
| Data transfer | `SpliceOp`, `TeeOp` |
| Control and polling | `NopOp`, `CancelOp`, `TimeoutOp`, `LinkTimeoutOp`, `PollAddOp`, `PollRemoveOp` |

`TimeoutOp` measures elapsed time alone and expires with raw `-ETIME`. A standalone `LinkTimeoutOp` on Backend has no linked predecessor and completes with `-EINVAL`. For a linked deadline, queue both SQEs on an exclusively driven raw ring before polling. Track the accepted prefix and both terminal results. [Released raw pair](https://github.com/hayabusa-cloud/uring/blob/v0.1.1/README.md#deadline-composition)

## File positions

`ReadOp`, `WriteOp`, `ReadFixedOp` and `WriteFixedOp` carry an `Offset int64`. Zero selects absolute file offset zero, a positive value selects that absolute offset, and `-1` uses and advances the file's current position. Values below `-1` fail submission with `ErrInvalidParam`. Let one `-1` operation on a file complete before submitting the next; overlapping operations start at an unspecified position. `ReadVOp` and `WriteVOp` always start at offset zero.

## Poll control

For a `PollAddOp`, `Backend.Submit` returns the correlation token. `CancelOp` cancels by token. `PollRemoveOp` removes the old poll request by passing `Target` as the old `user_data` to `uring.PollUpdate`, with zero values for the new `user_data`, events and update flags. `uring.AsyncCancelFD` is the separate fd-based operation.

## Streams and connection effects

`StreamBackend.Subscribe` accepts `AcceptMultiShotOp` and `ReceiveMultiShotOp`.

`SendDataOp`, `RecvDataOp`, `CloseConnOp` and `ThrowProtocol` (`kont.Throw[ProtocolError]`) act on an existing connection. `DialOp` and `AcceptConnOp` acquire a connection.

The modeled operation row covers one-shot, multishot stream, connection, and connection-acquisition operations. In `EffHandler` and `EffMiddleware`, `ThrowProtocol` checks ambient `Conn` affinity (`ErrConnectionAffinity` and ambient close on mismatch), reports `*ProtocolError`, discards the continuation, and closes the connection. Unhandled `kont` operations, including `DialOp` and `AcceptConnOp`, report `ErrUnsupportedEffect`, discard the continuation, and close the ambient connection. Acquisition requires its own interpreter. Runtime policy can wrap an operation while preserving its contract.

The direct backend borrows caller-owned buffers until completion. `Runtime.Send` keeps a bounded copy until completion or terminal cleanup. If submission pressure makes it return `iox.ErrWouldBlock`, the runtime has accepted the copy and owns the retry. Repeating the call can duplicate the send. [Runtime implementation](../../runtime.go)

The socket send, receive and multishot receive operations pass their descriptor directly to uring. `ReceiveMsgOp` uses a `PollFd` stored in its extended submission entry.
