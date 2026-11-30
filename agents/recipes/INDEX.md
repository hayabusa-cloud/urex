# Task Recipes

Read the [core](../core.md) and selected [surface](../surfaces/INDEX.md). Recipes specify ownership, acceptance, pending/error paths, retirement and checks.

| Task | Recipe | Surface |
|------|--------|---------|
| Submit one request | [request.md](request.md) | Backend; LoopBackend when interpretation is needed |
| Consume repeated kernel events | [stream.md](stream.md) | StreamBackend |
| Build a service | [service.md](service.md) | Runtime |
| Own native messages and workflows | [native.md](native.md) | Runtime with Policy and Framed |
| Compose a protocol or peer | [protocol.md](protocol.md) | Chosen execution surface plus explicit composition |
| Cancel, close or stop | [shutdown.md](shutdown.md) | The owner of the affected requests/resources |

Finish with [verification](../verify.md); use [specialist workflows](../skills/INDEX.md) for additional outputs.
