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
	urex.GuardExprMiddleware(nil, contexts, rule),
)
```

`WithConnContext` creates entries on inbound accept. When an entry is missing, as on an ordinary outbound connection, both guard middlewares forward the data and `NewGuardedCodeDispatcher` calls the matched handler without checking tree guards. To enforce a rule in both directions, configure a `PolicyRule` at `DeliveryFrontier`. [Connection policy](../policy.md) · [`TestDeliveryGuardDirections`](../../policy_test.go#L440)

Both guards capture the rule list when you create the middleware and evaluate it on each data event with an entry. Keep any operands retained by a `cove` expression unchanged for its lifetime.

## Boundary before message logic

Place `MessageBoundaryMiddleware` or `FramerMiddleware` before a handler that reads a message field. If `CodeDispatcher` extracts the code from the first byte, framing after dispatch can send a split header or a payload fragment to the wrong handler. Route data through the tree and put logic that needs accept, written, or tick events on the path that receives those events. `CodeDispatcher` sends its non-data events to its fallback. [Wire formats](README.md#matching-the-wire-format)

## Runtime binding

Use `NewEchoHandler`, `NewForwardHandler`, `NewEffHandler` or `NewSessionHandler` even when embedding the handler. Pass `nil` for the runtime to defer binding until `NewRuntime`. For example, `urex.NewEchoHandler(nil)` is ready for registration. A zero-value `urex.EchoHandler` lacks the runtime reference and fails registration with `ErrInvalidHandlerGraph`.

Built-in middleware that takes a runtime also accepts `nil` during setup. A custom handler that needs the runtime implements `RuntimeBinder` on a non-nil pointer.

```go
type runtimeHandler struct {
	urex.NoopHandler
	rt *urex.Runtime
}

func (h *runtimeHandler) BoundRuntime() *urex.Runtime { return h.rt }
func (h *runtimeHandler) BindRuntime(rt *urex.Runtime) { h.rt = rt }
```

Use `RuntimeChildrenProvider` to expose a custom container's children. Keep the graph finite and the children stable and non-nil. Register every child provider as a pointer, even if it currently has no children.

Embedding `*urex.ServeMux` or `*urex.CodeDispatcher` can give a wrapper `s` the same child traversal. A mux that registers `s` may then reach `s` again during binding, even if its data callback never forwards an event. Use `mux.HandleAny(&s)` to keep that traversal. If the wrapper only needs a reference, use a named field such as `mux *urex.ServeMux`. [Registration tests](../../runtime_bind_public_test.go)

That traversal binds the embedded container itself. Later registrations on the embedded mux inherit its runtime. Initialize every pointer along the path to an embedded handler. A nil pointer anywhere along a built-in binding path causes `ErrInvalidHandlerGraph`. If competing methods hide a dependency, list it explicitly in `RuntimeChildren`.

A bound instance belongs to one runtime for its lifetime. `NewRuntime` checks the graph before and after ring options run. It returns `ErrInvalidHandlerGraph` for a provider passed by value. If an option registers a shared dependency on another bound mux, that registration stands and construction returns `ErrHandlerBound`.

Serialize late registration with runtime use. A bound `ServeMux` panics with the corresponding error before installing any part of a rejected registration. [Binding interfaces](../../runtime_bind.go)

## State retirement

A custom handler that owns per-connection state can implement `FinalizeConn(urex.Conn)`. Expose it through the handler graph so the runtime can call it even if a router suppresses disconnect. The container supplies the child, and the child releases its own state. [Finalizer duties and cleanup order](safety.md#connection-lifetime)
