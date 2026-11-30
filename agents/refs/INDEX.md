# References

| Question | Reference |
|----------|-----------|
| Which operations can run on each surface? | [Operation types and operands](operation-surface.md) |
| How does the kernel report completion, cancellation, and selected buffers? | [Linux io_uring](linux-io-uring.md) |
| Which poller receives a completion, and when can a token be reused? | [Completion routing](completion-routing.md) |
| Who owns a returned fd, a borrowed buffer, or a pending request? | [Resource ownership](resource-ownership.md) |
| How do progress and route liveness relate to errors? | [Nonblocking outcomes](nonblocking-outcomes.md) |
| Who interprets an operation and who owns its finalization? | [Algebraic effects](algebraic-effects.md) · [Effect runners](effect-runners.md) |
| How do wrappers compose, and when can one implement a shallow handler? | [Middleware algebra](middleware-algebra.md) · [Shallow handlers](shallow-handlers.md) |
| What can a guard learn from a world or context? | [Modal logic](modal-logic.md) |
| What belongs to the endpoint, and what must its peer implement? | [Session workflows](session-workflow.md) · [Client–server duality](client-server-duality.md) |

For the package judgment and its premises, use the [formal model](../formal/INDEX.md). For the implementation and tests behind a claim, use the [implementation map](../notes/implementation-shape.md) and [verification scope](../notes/verification-boundary.md).
