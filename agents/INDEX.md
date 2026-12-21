# urex Task Router

Choose the API by who will poll it and who will own resources after a call returns. Compare the polling and ownership rules in [execution surfaces](surfaces/INDEX.md). For admission, completion, and release across APIs, see the [core contracts](core.md).

## Task → Surface → Checks

| Task | Start here | What to account for |
|------|------------|---------------------|
| Submit one kernel request | [Backend](surfaces/backend.md) · [Request recipe](recipes/request.md) | Match the completion token and keep operands live until the target settles. |
| Run a suspended computation | [LoopBackend](surfaces/loop-backend.md) | Give the loop one-shot replies. Keep operands live until the native owner reaps the target completion, even after `Loop.Drain` returns. |
| Process repeated accept or receive events | [StreamBackend](surfaces/stream.md) · [Stream recipe](recipes/stream.md) | Inspect each value and error, including on the final event. |
| Serve connections with callbacks | [Runtime](surfaces/runtime.md) · [Service recipe](recipes/service.md) | Track callback borrows, send acceptance, and reentrant close. |
| Reply when output capacity is limited | [Retry a write](skills/retry-a-write.md) · [Guarded TCP reply](../examples/guarded-runtime/README.md#follow-one-reply) | Keep a refused write pending. After acceptance, track one local result. |
| Receive or send framed messages | [Native recipe](recipes/native.md) | Reserve input capacity and return retained messages and send receipts. |
| Host a byte-stream or UDP protocol | [ByteStream](../docs/transports.md#raw-streams) · [Datagrams](recipes/protocol.md#udp-receives-and-replies) · [Driver](../docs/transports.md#bounded-protocol-service) | Choose who owns framing, packet retries, and the next wake. |
| Compose handlers or implement a peer | [Middleware and effects](compose.md) · [Protocol recipe](recipes/protocol.md) | Preserve handler order, check guards at delivery or resume, and map endpoint actions to wire data. |
| Observe the owner's activity | [Observations](../docs/observations.md) | Keep retirement working even when exported events are dropped. |
| Cancel, close, or stop | [Shutdown recipe](recipes/shutdown.md) | Settle target and control completions and any caller-held resources. |

## Find Detail

For a package change, use [contributor guidance](contribute.md) and [verification](verify.md). For a semantic change, follow the [formal dependencies](formal/INDEX.md#dependency-directed-reading) of the affected contract.

[Detailed guides](guide/INDEX.md) · [Recipes](recipes/INDEX.md) · [Specialist workflows](skills/INDEX.md) · [Source references](refs/INDEX.md) · [Package notes](notes/INDEX.md)
