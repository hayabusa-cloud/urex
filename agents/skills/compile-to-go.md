# Compile to Go

Start with a judgment or requirement map. Select an existing operation, handler, middleware, or execution surface that supplies the required authority. The mapping guide identifies the Go carrier for each formal construct. [Go mapping](../guide/compile-to-go.md#mapping) · [Model components](../formal/INDEX.md#projection-map)

1. Identify the call that changes ownership, the evidence it returns, and the code that handles refusal. Keep effects, guard evaluation, session transitions, and completion routing with their respective owners.
2. Implement the accepted path, pending state, and terminal cleanup. Bound retained copies and give data that outlives a callback its own backing. For a handler graph, make runtime-aware children reachable through the binding API. [Code rules](../guide/code-rules.md)
3. Compile the affected packages and examples. Exercise the branches in the judgment. For submit, completion decoding, route lookup, or dispatch changes, inspect escapes and measure allocations on first use and reuse. Update caller-facing documentation when behavior changes. [Verification](../verify.md)

Give the Go entry point, the resource transitions it implements, and the checks that cover them.
