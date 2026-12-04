# Compile client code

Start with the checked client protocol, its effect polarities, and the target runtime. Use a higher-order computation for protocol composition, an explicit state machine for generated execution, or the target's native adapter when it lacks `io_uring`. [Client projection](../guide/client-duality.md)

1. Map each send and receive to target I/O, each select and offer to a branch, and each close to a single release. After close, invalidate the endpoint. Apply the selected transport’s framing to the protocol’s payload bytes. [Wire contract](../formal/cross-target-parity.md#local-boundary)
2. Preserve logical state on `wouldBlock`. Record the identity returned by a new submission. Carry stream liveness separately and project it to `errMore` only at an outer boundary that admits that outcome.
3. Translate each declared effect on the side that owns it. Check that the generated states preserve recursive scope, guardedness, and contractivity. [Session rules](../formal/sessions-outcomes.md)

Build or typecheck the generated client. Show which target calls implement the dual actions and who owns their operands through completion. If a target check is unavailable, identify the unverified behavior.
