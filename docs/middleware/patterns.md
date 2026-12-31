# Middleware patterns

## Ordered chain

`urex.Apply(base, first, second)` is `first(second(base))`. The second wrapper runs only if the first delegates. `urex.Chain(first, second)(base)` builds the same chain. Register a data filter after a decoder when its decision depends on a complete message. [Filtering blank lines](../../examples/middleware-chain/README.md#filter-after-finding-the-line)

You can reuse the input slice after calling `Chain`. Each installation runs the original constructors again. The same rule applies to the option lists passed to `EffMiddleware` and `SessionMiddleware`. Each handler gets its own state. Any variables captured by your functions remain live.

For immediate setup, `Apply` and [lobby.NewWithPolicy](../../lobby/lobby.go) keep the original order even if an inner constructor replaces entries in the input slice. Options run in the order supplied. Finish concurrent writes before setup.

## Context before guards

Use the same `ConnContextMap` for the context wrapper and its guard. The outer wrapper installs the entry on accept and updates it before delegating data. In an accept handler, `ConnContextFrom(ctx)` also reads the entry. In later handlers, use `contexts.Lookup(conn)`.

Use a separate map for each runtime. Registering a guard or a guarded dispatcher binds its map even when it joins the graph first. Only `WithConnContext` installs cleanup. A conflicting map causes `NewRuntime` to return `ErrHandlerBound` or a bound `ServeMux` to panic with that error before registration.

```go
contexts := urex.NewConnContextMap()
rule := urex.RequireConnExpr("alive", urex.IsAliveExpr())
handler := urex.Apply(base,
	urex.WithConnContext(contexts),
	urex.GuardMiddleware(nil, contexts, rule),
)
```

`RequireConn` names a predicate and `RequireConnExpr` names an expression. Both return a `ConnRule` for `GuardMiddleware` or `GuardConn`. The middleware copies the rule list at registration and checks each data event against one snapshot. Keep any operands borrowed by an expression unchanged while the rule is in use.

`WithConnContext` creates entries on inbound accept. When an entry is missing, as on an ordinary outbound connection, `GuardMiddleware` forwards the data and `NewGuardedCodeDispatcher` calls the matched handler without checking tree guards. To enforce a rule in both directions, configure a `PolicyRule` at `DeliveryFrontier`. [Connection policy](../policy.md) · [`TestDeliveryGuardDirections`](../../policy_test.go#L440)

## Boundary before message logic

Place `MessageBoundaryMiddleware` or `FramerMiddleware` before a handler that reads a message field. If `CodeDispatcher` extracts the code from the first byte, framing after dispatch can send a split header or a payload fragment to the wrong handler. Route data through the tree and put logic that needs accept, written, or tick events on the path that receives those events. `CodeDispatcher` sends its non-data events to its fallback. [Wire formats](README.md#matching-the-wire-format)

## Runtime binding

Use `NewEchoHandler`, `NewForwardHandler`, `NewEffHandler` or `NewSessionHandler` even when embedding the handler. Pass `nil` for the runtime to defer binding until `NewRuntime`. For example, `urex.NewEchoHandler(nil)` is ready for registration. A zero-value `urex.EchoHandler` lacks the runtime reference and fails registration with `ErrInvalidHandlerGraph`.

Pass the pointer returned by a handler or dispatcher constructor to `HandleAny`. Dereferencing a dispatcher preserves its fallback callbacks but loses access to its children during binding. Registration rejects that value even when a wrapper embeds it.

Assigning a `ServeMux` saves its current registrations. Later additions affect only the copy you extend. Assignment shares the backing arrays, so a saved copy can keep later callback captures alive. Use `base.Clone()` when the two copies need independent registration storage. Both forms share the existing callbacks and child handlers. To extend the same live mux, keep its pointer.

A copy of a bound mux keeps the same runtime. The runtime retains the handler pointers it binds through any copy, even if you discard that copy. Use a fresh mux for a separate runtime.

Built-in middleware that takes a runtime also accepts `nil` during setup. A custom handler that needs the runtime implements `RuntimeBinder` on a non-nil pointer.

```go
type runtimeHandler struct {
	urex.NoopHandler
	rt *urex.Runtime
}

func (h *runtimeHandler) BoundRuntime() *urex.Runtime { return h.rt }
func (h *runtimeHandler) BindRuntime(rt *urex.Runtime) { h.rt = rt }
```

Use `RuntimeChildrenProvider` to expose a custom container's children. Keep the graph finite and the children stable and non-nil. Pass the original pointer for any handler with a `RuntimeChildren`, `BindRuntime` or `FinalizeConn` hook. This applies even if a value can handle events and only the pointer has the hook. A binder must also implement `BoundRuntime`.

Embedding `*urex.ServeMux` or `*urex.CodeDispatcher` can give a wrapper `s` the same child traversal. A mux that registers `s` may then reach `s` again during binding, even if its data callback never forwards an event. Use `mux.HandleAny(&s)` to keep that traversal. If the wrapper only needs a reference, use a named field such as `mux *urex.ServeMux`. [Registration tests](../../runtime_bind_public_test.go)

That traversal binds the embedded container itself. Later registrations on the embedded mux inherit its runtime. Initialize every pointer along the path to an embedded handler. A nil pointer anywhere along a built-in binding path causes `ErrInvalidHandlerGraph`. If competing methods hide a dependency, list it explicitly in `RuntimeChildren`.

A bound instance belongs to one runtime for its lifetime. `NewRuntime` checks the graph before and after ring options run. The final check determines which handlers to bind. All `RuntimeChildren` calls for that registration finish before the first `BindRuntime` call. Passing a provider, binder or finalizer by value returns `ErrInvalidHandlerGraph`. If an option registers a shared dependency on another bound mux, that registration stands and construction returns `ErrHandlerBound`.

Keep installed receivers and their dependencies stable, including embedded pointers. Use `ServeMux.Handle` or `HandleAny` to extend the graph. The runtime can stop a walk at an installed pointer because it already checked and bound that subtree. Registering the same pointer twice still adds two callbacks. Keep `BindRuntime` limited to recording the owner. If a hook panics, the runtime cannot undo changes the hook made.

Serialize late registration with runtime use. A bound `ServeMux` panics on the first failed check before installing any part of a rejected registration. If a graph contains both a foreign handler and a new service, either error can surface first. [Binding interfaces](../../runtime_bind.go)

## State retirement

A custom handler that owns per-connection state can implement `FinalizeConn(urex.Conn)`. The runtime calls it even if a router suppresses disconnect. Reaching the same handler pointer along several paths registers it once. [Finalizer duties and cleanup order](safety.md#connection-lifetime)

If only the child owns cleanup, use a named field such as `child *tracker` and return it from `RuntimeChildren`. Embedding `*tracker` can promote its `FinalizeConn` method to the wrapper. Registering both pointers then calls the child's method twice. [Registration tests](../../composition_ownership_test.go)
