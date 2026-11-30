# Cross-Target Parity Projection

Cross-target parity applies when a `urex` downstream system projects the same protocol onto another runtime target.

## Runtime Semantic Obligations

Both implementations must preserve session duality, outcome cases, route liveness, ownership and exactly-once terminal release. State the runtime assumptions needed for each target.

## Local Boundary

For a generated client, show that its endpoint state machine follows the projected protocol. Runtime events describe execution. The protocol owner defines the bytes on the wire.

`urex` does not prescribe byte order, field layout, framing, tags, or length encoding. A protocol package that owns a wire format must define and verify those laws in its own formal system.
