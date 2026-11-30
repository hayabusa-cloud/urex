# Review runtime safety

Trace one accepted operation and one refusal. For each descriptor, buffer, token, route, timer, endpoint, or suspension, identify its owner, the event that transfers it, and the evidence that permits release.

| Boundary | Case to trace |
|----------|---------------|
| Submission and retry | Distinguish a refused submission from an accepted copy. On a one-shot retry, record the token returned by the new submission even if its numeric value repeats. `Runtime.Send` can accept bytes and return `iox.ErrWouldBlock`. [Admission](../core.md#admission-and-outcomes) |
| Routing and polling | Match the reply to a live route. Keep a target token reserved while an accepted control still names it. Stream cancellation checks both token and generation. On a shared ring, deliver queued output before waiting. A non-idle wait error returns zero completions. Track `More`, event errors, and selected buffers independently. [Completion routing](../refs/completion-routing.md) |
| Cancellation and shutdown | Exercise both control/target completion orders for connections, listeners, and timers. Settle each target before closing its descriptor. A drain timeout retains routes and backing for retry by the same owner. Account for late successful accepts. [Shutdown](../recipes/shutdown.md) |
| Lifecycle and binding | `Start` binds its context once. A fatal accept rearm retires the listener. Check reentrant close, binding conflicts before graph mutation, and suppressed disconnect delivery. A reachable `ConnFinalizer` releases its own state while active callback borrows remain valid. [Runtime and handler rules](../guide/code-rules.md#runtime) |
| Callback data and queues | Connection-scoped effects use the ambient connection. Successor suspensions own retained receive bytes. Limit a delegated message slice to `cap == len` so a handler cannot overwrite the undispatched suffix. Check send and input bounds, overflow, and terminal cleanup. [Effect bridge](../guide/code-rules.md#effect-bridge) |
| Shared state | `ReadPool.Buffer` expires at `Release`. `Participants` synchronizes membership. Its elements need their own serialization, and `ForEach` callbacks cannot reenter the collection. [State collections](../guide/code-rules.md#state-collections) |

For each finding, give the operation sequence, the violated contract, and the test or source path that demonstrates it. [Verification](../verify.md)
