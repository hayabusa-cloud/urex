# Implementation map

| Operation | What to trace | Go source |
|-----------|---------------|-----------|
| `Backend.Submit` → one-shot completion | Match the completion to the submission token. When `takt.Loop` owns the replies, its `LoopBackend` must be their sole reader. A direct `Backend.Poll` can consume the reply the loop is waiting for. | [One-shot backend](../../backend.go) · [Loop adapter](../../loop_backend.go) |
| `StreamBackend.Subscribe` → `StreamBackend.Poll` | Follow a subscription through its terminal event. On a shared ring, each poller queues completions that belong to the other. | [Stream routes](../../stream_backend.go) · [Shared queues](../../completion_queue.go) |
| `Runtime.Send` → `HandleWritten` | A short write advances the offset of the queued payload. On a live connection, `Runtime` calls `HandleWritten` once the entire payload has been written. | [Send queue](../../sendq.go) · [Runtime dispatch](../../runtime.go) |
| `Runtime.Close` → `ConnFinalizer.FinalizeConn` | Find how the runtime discovers finalizers and invokes them when a connection starts closing. | [Handler binding](../../runtime_bind.go) · [Connection close](../../runtime.go) |
| `Framed.TrySend` → `Receipt.Observe` | Follow the sealed record into the output queue and the host completion back to its receipt. `ByteStream` shares this path for unframed bytes. | [Records and receipts](../../native.go) · [Send completion](../../native_runtime.go) · [Byte stream](../../byte_stream.go) |
| `Datagrams.TrySubmit` → `PacketAttempt.Observe` | Follow a single packet through publication, optional cancellation and the terminal send result. | [Packet attempts](../../datagram_attempt.go) · [Datagram I/O](../../datagram_runtime.go) |
| `EffHandler` or `SessionHandler` resumes | Find how the next connection event resumes a suspended effect or retries a session operation. | [Effect dispatch](../../effhandler.go) · [Session steps](../../session.go) |
