# Multi-Target Canon Projection

`urex` supplies the Go runtime target. A client or peer on another target can use the same source term when its mapping satisfies the law below.

## Law

Start from one source term. Each target mapping must preserve its meaning and expose its costs. Keep the Go runtime policy in `urex` and the codec with the protocol that defines it.

## Local Mapping

Map the term to its Go execution in `urex`. If it also has a client or peer on another target, give that target its own mapping from the same term.

Each target keeps its own mapping and verification records. Peers must agree on the protocol’s payload encoding and the selected transport’s framing. [Wire contract](cross-target-parity.md#local-boundary)
