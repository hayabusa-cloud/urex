# Execution Surfaces

Choose the surface by who will drive the work and what that owner must remember until it settles. All four follow the [common contracts](../core.md).

| Surface | Who advances it | What identifies the work | What the owner must settle |
|---------|-----------------|--------------------------|----------------------------|
| [Backend](backend.md) | Caller submits and polls one-shot I/O | Token for one native submission, with a typed `CQEResult` | Keep operands live through the target completion. Transfer or close each acquired fd. |
| [LoopBackend](loop-backend.md) | Caller drives `takt.Loop` through the one-shot adapter | The loop pairs a suspension with its current token. Materializing the completion can box a value. | The caller still owns operands and ring retirement after the loop drains its suspensions. |
| [StreamBackend](stream.md) | Caller drives multishot subscriptions | `RouteID` identifies the subscription. `More` says whether it stays live. Each successful accept delivers an fd, including on the final event. | Drain the route to its terminal event, handle each acquired fd and honor selected-buffer lifetimes. |
| [Runtime](runtime.md) | One owner calls `Poll` or `Run`. Runtime routes raw completions and dispatches handlers. | Internal tokens identify host requests. Handlers borrow a `Conn`. A native send receipt identifies one accepted record across its host attempts. | Runtime settles its host targets before closing the fd. The application returns retained messages and receipts. |

`LoopBackend` and its underlying `Backend` consume the same one-shot completions. When a caller uses both `StreamBackend` and its `Backend()`, it services both poll methods serially. Direct callers stop the ring after its requests settle.

`Runtime` polls its backend directly. Select [transport and driver bindings](../../docs/transports.md) on that owner and add [effects, guards or session workflows](../compose.md) where needed. Each card links its admission rules, costs and sources. Follow the matching [recipe](../recipes/INDEX.md) and [verification](../verify.md).
