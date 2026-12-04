# Client duality

A peer implements the dual of the protocol’s actions. Each runtime owns its local descriptors, callbacks, buffers, and scheduling. The protocol defines which bytes represent its actions. [Duality equations](../refs/client-server-duality.md)

## Contract

Start from the server’s normalized protocol. Pair send with receive, select with offer, and close with close. Check both protocols for variable scope, guardedness, and contractivity. Taking the dual twice must recover the source up to alpha-renaming and guarded unfolding. `sess` provides endpoint operations over a local transport. Supply the derivation or checker for duality and enforce post-close behavior in the protocol. [Recursive protocols](../formal/guardedness-contractivity.md) · [Session contract](../formal/sessions-outcomes.md)

## Projection Steps

1. Identify which server events perform a protocol action and which are local runtime notifications. A local `HandleWritten` alone tells the peer nothing about message delivery.
2. Map the dual actions to the client’s runtime and make effect polarity explicit. Encode the protocol’s payloads with the framing expected by the peer. [Wire contract](../formal/cross-target-parity.md#local-boundary)
3. Preserve the progress and ownership represented by each outcome. `sess` transport admits `nil` and `iox.ErrWouldBlock`. A retried operation can acquire a new token. An outer stream carries liveness separately and can project it to `errMore` where its contract admits that case.

## Generation Boundary

Use the target’s own I/O API when `io_uring` is unavailable. Check the target’s release and retry rules against the dual actions, then build or typecheck the result. [Derive the client protocol](../skills/generate-client-formal-system.md) · [Compile the client](../skills/compile-client-code.md)
