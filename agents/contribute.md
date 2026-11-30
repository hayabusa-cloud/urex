# Contribute to urex

## Scope and Layout

Keep runtime, backend, handler, and middleware code in the root Go package. A new subpackage introduces a separate import path. Use the stack's existing dependencies and syscall interfaces. Protocols own their codecs and application policy. [Package overview](../README.md)

For a semantic change, identify the affected [execution contract](core.md), follow its [formal dependencies](formal/INDEX.md#dependency-directed-reading), and update the model before changing the Go behavior. Update GoDoc, translated READMEs, and examples that describe the caller's contract. [Writing conventions](guide/style.md) · [Example placement](skills/write-examples.md)

## Semantic and Cost Gates

Exercise the caller's acceptance, refusal, and release paths. For changes to submit, poll, decode, route lookup, or callback dispatch, check escapes and allocations on first use and reuse. Compare with direct execution under the same ownership and cleanup requirements. [Verification](verify.md)

## Guidance and Evidence

Keep package-wide rules in the root [AGENTS.md](../AGENTS.md). Put an API contract on its execution card, a sequence of calls in a recipe, and a formal law with its premises in the model. A [package note](notes/INDEX.md) can explain a design decision or trace behavior through source and tests. For public execution evidence, link to the relevant test or published CI job and state what it exercises.
