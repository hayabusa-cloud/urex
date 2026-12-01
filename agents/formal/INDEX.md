# Formal Index

Use the model to relate an operation to the resources it consumes, the observations it produces, and the obligations that survive it.

## Status Boundary

The model states what a correct implementation must do. Check implementation claims against the Go source. A runtime claim also needs execution of the relevant cases on the target it names. [Source checks](../notes/verification-boundary.md#current-source-correspondence) · [Native regression tests](../notes/verification-boundary.md#native-regression-tests)

The model covers one-shot and multishot I/O, connection effects, `ReadPool` borrows, participant state, bounded `Policy` admission and deadlines, native `Framed`/`ByteStream`/`Inbox` streams, `Datagrams`/`PacketAttempt`, `Driver` service and finite workflows; parameterized state-space and mechanized proof obligations live in `spec/` and `proofs/`. It relates the raw completion (`CQEResult`) to what the owner can observe. In particular, the kernel’s `MORE` flag, `StreamCompletion.More` and the control outcome `errMore` each have a distinct meaning. `HasValue` can be true on a final event. `Value` carries the result and `EventErr` carries an event error independently of poll failure. Permission to retry a logical operation says nothing about the lifetime of its previous token. [Parameterized specs](../../spec/README.md) · [Lean proofs](../../proofs/README.md)

## Dependency-Directed Reading

Start with the guide for the API you use. For a change in meaning, follow the route below and each premise the argument depends on. Use the full reading order when a change affects the whole model. For a navigation edit, check links and confirm that the technical content is preserved.

| Affected contract | Start with |
|-------------------|------------|
| Outcomes, admission and retirement | [overview](overview.md), [kernel](kernel.md), [typing](typing.md), [reduction](reduction.md) |
| Completion routing and resource observation | [coeffects/runtime](coeffects-runtime.md), [runner](reify-runner.md), [runtime dependencies](runtime-dependencies.md) |
| Middleware order or affine correspondence | [middleware](middleware.md), [typing](typing.md), [reduction](reduction.md) |
| Effects and Go specialization | [two worlds](two-world.md), [compilation](compilation.md), [abstraction](abstraction.md) |
| Session or client projection | [sessions/outcomes](sessions-outcomes.md), [guardedness](guardedness-contractivity.md), [cross-target parity](cross-target-parity.md) |
| Policy, native streams, datagrams, drivers or finite workflows | [overview](overview.md#state-retained-across-owner-turns), [reduction](reduction.md#resource-retirement-reduction), [metatheory](metatheory.md#runtime-laws), [service](../../spec/service.md), [workflow](../../spec/workflow.md), [proofs](../../proofs/README.md) |
| General correctness or cost claim | [properties](formal-properties.md), [metatheory](metatheory.md), [guardrails](formal-guardrails.md), [verification](../verify.md) |

## Reading Order

| Step | File | Role |
|------|------|------|
| 1 | [overview.md](overview.md) | Whole package judgment and surface map. |
| 2 | [kernel.md](kernel.md) | Component assignment and no-collapse law. |
| 3 | [syntax.md](syntax.md) | Local syntax, operation row, and observation forms. |
| 4 | [coeffects-runtime.md](coeffects-runtime.md) | Context, runner evidence, and CQE bridge. |
| 5 | [typing.md](typing.md) | Ownership and outcome typing obligations. |
| 6 | [reduction.md](reduction.md) | Outcome, route, and handler reduction laws. |
| 7 | [reify-runner.md](reify-runner.md) | `kont` reification and runner realization. |
| 8 | [compilation.md](compilation.md) | Go projection rules. |
| 9 | [sessions-outcomes.md](sessions-outcomes.md) | Session and outcome laws. |
| 10 | [metatheory.md](metatheory.md) | Preservation, progress, and adequacy scope. |
| 11 | [formal-guardrails.md](formal-guardrails.md) | Rejection rules for invalid projections. |
| 12 | [abstraction.md](abstraction.md) | Go operations expressed in the formal model. |
| 13 | [middleware.md](middleware.md) | Host middleware algebra and affine shallow-handler correspondence with explicit zero-call discharge. |
| 14 | [formal-properties.md](formal-properties.md) | Well-formedness, preservation, progress, and impossibility obligations. |
| 15 | [reasoning.md](reasoning.md) | Form a judgment, trace its reductions, and check the corresponding Go behavior. |
| 16 | [two-world.md](two-world.md) | Cont/Expr split. |
| 17 | [modeling-vocabulary.md](modeling-vocabulary.md) | Local vocabulary. |
| 18 | [multi-target-canon.md](multi-target-canon.md) | Cross-target projection. |
| 19 | [guardedness-contractivity.md](guardedness-contractivity.md) | Guarded recursion and contractivity. |
| 20 | [cross-target-parity.md](cross-target-parity.md) | Cross-target runtime parity. |
| 21 | [target-mapping.md](target-mapping.md) | Go and repository mapping. |
| 22 | [runtime-dependencies.md](runtime-dependencies.md) | Stack dependency boundary. |

## Projection Map

| Model component | `urex` carrier |
|-----------------|----------------|
| `Gamma` | Go values, options, handlers, middleware, operation values. |
| `Delta` | Operation row, handler cases, submit/poll/dispatch actions. |
| `Theta` | fd, listener, read and accepted-send buffers, token, route, timer, endpoint, suspension. |
| `chi` | `ConnContext`, `ConnReqExpr`, `RuntimeWorld`, step-indexed witnesses. |
| `Sigma_0 => Sigma_1` | Checked role-local session-frontier transition; `Sigma` alone is the current frontier. |
| `Mu` | CQE, `user_data`, token route table, cancellation, queue-first poll order, and runner state. |
| `Phi` | Conditions for progress, retry and exactly-once release. These include poll order, target settlement before descriptor retirement, limits on retained data and slice capacity, and handler binding. |
| `Obs[P,E]` | Derived observable carrier: progress or acceptance evidence paired with `Ctrl[E]`. |
| `Pi` | Explicit outcome-merge policy. |

`Ctrl[E] = {ok, wouldBlock, errMore} + fail(E)` gives the control outcomes. `Pi` determines how outcomes may be combined. [Notation](overview.md#judgment)

## Closure

The model covers its stated scope when all of the following conditions hold.

- **API coverage.** Each guide covers one part of the model. Match the modeled operations and connection effects to the exported Go types. Keep `Backend`, `StreamBackend` and `Runtime` distinct. `LoopBackend` adapts one-shot I/O for `takt`. [Operation types](../refs/operation-surface.md) · [Connection effects](../../effects.go)
- **Outcomes.** Use `errMore` for the formal control case. For `Runtime.Send`, record both admission and the return value. Under submission pressure the runtime can accept the bytes and return `iox.ErrWouldBlock`. The runtime then owns the retry.
- **Observations.** Derive `Obs[P,E]` outside the `J_urex` judgment by pairing the payload with `Ctrl[E]`. `RuntimeWorld` supplies observations only. `Sigma` records the local session frontier. The runner retains scheduling and finalization authority.
- **Resource lifetime.** When closing a descriptor, cancel or drain its outstanding requests and wait for each request’s own terminal completion. Settle a listener’s accept routes before closing it. A shutdown drain timeout leaves live routes and their backing storage with the owner. A descriptor is reusable only after target settlement and close. Dispatch an event only when its token identifies a live route.
- **Retained data.** Bound accepted sends and queued effect input. A successor suspension must own any direct receive data it keeps after `HandleData` returns. Limit a delegated message slice’s capacity to its length so the handler cannot overwrite the undispatched suffix.
- **Polling and binding.** Use bounded queues for completions belonging to the other polling surface. Return queued completions before waiting on the ring. If a wait reports a non-idle error, return it immediately with zero completions. Preserve selected-buffer identity and expose a public binding path to every runtime-aware handler in the graph.
- **Sessions.** The session transport admits success and `wouldBlock`. Socket encoding belongs to the protocol that maps the local exchange to bytes. The caller or its protocol tool supplies duality evidence. Recursive sessions must be scoped, guarded and contractive.
- **Middleware.** A Go wrapper may call `next` more than once. To model a shallow source handler, keep `next` within the current event and call it at most once. A branch that skips it must discard the continuation at a terminal point, with no resources or session transitions left for that continuation. Modeling repeated calls requires a separate proof that the authority involved can be duplicated. [Middleware conditions](middleware.md#source-correspondence)
- **Evidence.** Support allocation claims with source analysis or measurements. Report local checks at their actual scope and reserve runtime certification for the tested Linux configuration.
