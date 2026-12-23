# urex caller guide

Choose [who polls and owns resources](surfaces/INDEX.md). Use the [core contracts](core.md#admission-and-outcomes) to decide whether a call accepted work and who retries it.

## Choose a task

| Task | Start here | What to check |
|------|------------|---------------|
| Submit one request | [Backend](surfaces/backend.md) · [Request recipe](recipes/request.md) · [Operations](refs/operation-surface.md) | Match the entire batch before submitting again. Keep operands live through completion. |
| Run a suspended computation | [LoopBackend](surfaces/loop-backend.md) | Give the loop sole access to one-shot replies. Track native requests across `Loop.Drain`. |
| Accept or receive repeatedly | [StreamBackend](surfaces/stream.md) · [Stream recipe](recipes/stream.md) | Check value and error independently, even on the last event. |
| Share a ring | [Completion routing](refs/completion-routing.md#sharing-one-ring) | Service both queues serially, even when one poll returns zero. |
| Pass fds over a Unix socket | [Unix socket messages](refs/resource-ownership.md#unix-socket-messages) | Check control data on an empty datagram. After a positive short write, send the suffix without the rights. |
| Serve connections with callbacks | [Runtime](surfaces/runtime.md) · [Service recipe](recipes/service.md) | Respect callback lifetimes and handle close requests during dispatch. |
| Retry a write | [Send outcomes](skills/retry-a-write.md) · [Guarded TCP reply](../examples/guarded-runtime/README.md#follow-one-reply) | Keep refused work pending. Avoid replaying an accepted send. |
| Receive or send framed messages | [Native recipe](recipes/native.md) | Reserve input capacity and return retained messages and send receipts. |
| Host a byte-stream or UDP protocol | [ByteStream](../docs/transports.md#raw-streams) · [Datagrams](recipes/protocol.md#udp-receives-and-replies) · [Driver](../docs/transports.md#bounded-protocol-service) | Choose who owns framing, packet retries and the next wake. |
| Compose handlers or implement a peer | [Middleware and effects](compose.md) · [Protocol recipe](recipes/protocol.md) | Preserve handler order, recheck guards and map endpoint actions to wire data. |
| Observe the owner's activity | [Observations](../docs/observations.md) | Complete cleanup even if exported events are dropped. |
| Cancel, close or stop | [Shutdown recipe](recipes/shutdown.md) | Collect target and control results. Release caller-held resources. |

## Further reading

For a package change, use [contributor guidance](contribute.md) and [verification](verify.md). For a semantic change, follow the [formal dependencies](formal/INDEX.md#dependency-directed-reading) of the affected contract.

[Detailed guides](guide/INDEX.md) · [Recipes](recipes/INDEX.md) · [Specialist workflows](skills/INDEX.md) · [Source references](refs/INDEX.md) · [Package notes](notes/INDEX.md)
