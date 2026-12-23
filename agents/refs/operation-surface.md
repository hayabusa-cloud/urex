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

### Deadlines

`TimeoutOp` measures elapsed time alone and expires with raw `-ETIME`. A standalone `LinkTimeoutOp` on Backend has no linked predecessor and completes with `-EINVAL`. For a linked deadline, queue both SQEs on an exclusively driven raw ring before polling. Track the accepted prefix and both terminal results. [Linked deadline example](https://github.com/hayabusa-cloud/uring/blob/v0.1.4/README.md#deadline-composition)

## File positions

`ReadOp`, `WriteOp`, `ReadFixedOp` and `WriteFixedOp` carry an `Offset int64`. On a seekable file, a nonnegative offset requests an absolute byte position and leaves the shared file position unchanged. The default requests byte zero. `ReadVOp` and `WriteVOp` always submit offset zero. On a regular file opened with `O_APPEND`, Linux places ordinary, vectored and fixed-buffer writes at EOF even with an explicit offset. [Linux append handling](https://github.com/torvalds/linux/blob/v6.18/fs/read_write.c#L1633-L1654) · [Positional writes](https://man7.org/linux/man-pages/man2/pread.2.html#BUGS)

An offset of `-1` uses the current position of the open file description and updates it to the end of a successful transfer. Duplicated descriptors share that position. A separate open of the same file has its own position. When order matters, wait for each current-position operation to complete before submitting the next on the same description. [io_uring file positions](https://man7.org/linux/man-pages/man3/io_uring_prep_write.3.html#DESCRIPTION)

`Backend.Submit` first acquires a request context. An exhausted pool returns `ErrWouldBlock`. With a context available, an offset below `-1` returns `ErrInvalidParam`. Both errors leave the request unsubmitted. [Submission](../../backend.go) · [Offset tests](../../operation_test.go)

## Poll control

For a `PollAddOp`, `Backend.Submit` returns the correlation token. `CancelOp` cancels by token. `PollRemoveOp` removes the old poll request by passing `Target` as the old `user_data` to `uring.PollUpdate`, with zero values for the new `user_data`, events and update flags. `uring.AsyncCancelFD` is the separate fd-based operation.

## Streams and connection effects

`StreamBackend.Subscribe` accepts `AcceptMultiShotOp` and `ReceiveMultiShotOp`.

`SendDataOp`, `RecvDataOp`, `CloseConnOp` and `ThrowProtocol` (`kont.Throw[ProtocolError]`) act on an existing connection. `DialOp` and `AcceptConnOp` acquire a connection.

In a runtime-bound `EffHandler` or `EffMiddleware`, a matching `ThrowProtocol` reports `*ProtocolError`. A foreign connection operand reports `ErrConnectionAffinity`. Unhandled operations, including `DialOp` and `AcceptConnOp`, report `ErrUnsupportedEffect`. In each case the bridge discards the old continuation and requests close only if the original ambient connection is still open after `HandleError` returns. [Effect bridge](../guide/code-rules.md#effect-bridge)

The direct backend borrows caller-owned buffers until completion. `Runtime.Send` keeps a bounded copy until completion or terminal cleanup. If submission pressure makes it return `iox.ErrWouldBlock`, the runtime has accepted the copy and owns the retry. Repeating the call can duplicate the send. [Runtime implementation](../../runtime.go)

The socket send, receive and multishot receive operations pass their descriptor directly to uring. `ReceiveMsgOp` uses a `PollFd` stored in its extended submission entry. For `SCM_RIGHTS`, see [receiving descriptors and retrying short sends](resource-ownership.md#unix-socket-messages).
