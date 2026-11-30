# Formal Guardrails Projection

Guardrails prevent false equivalences between nearby components.

## Hard Separations

State how many times a handler can run, which messages it sees and in what order. A progress claim needs a temporal assumption or witness in `Phi`. Distinguish the requested effects (`Delta`), their context (`chi`) and the runner (`Mu`). `RuntimeWorld` supplies observations. For an implementation claim, name the Go operation, the assumption it must meet, and the test or proof that checks it. [Source checks](../notes/verification-boundary.md#current-source-correspondence)

Trace memory and dispatch authority through each event. Bound accepted data, give retained receive bytes an owner and protect the undispatched suffix of a message buffer. Expose every runtime-aware child through the public binding path. A claim about an affine shallow handler must account for every use of `next`. Calling it more than once requires separate evidence that the authority can be duplicated.

## Runtime Guardrails

- Scheduling can refine runner behavior (`Mu`) and temporal guarantees (`Phi`) while preserving the value type and effect row. Batching can change how completions arrive. Terminality still requires evidence for the particular route.
- Route timeout and cancellation evidence through `Mu` before classifying the result in `Ctrl`. `Pi` may constrain the routed evidence. Apply its merge only after `q_out` produces a control outcome. Releasing `Theta` on `fail(e)` requires `terminalPolicy(route,e,Pi,Phi)`. Keep effect operations in `Delta` and the session frontier in `Sigma`. `EventErr` is part of the observed payload. The session transport admits success and `wouldBlock`.
- Closing a descriptor, receiving a cancel CQE or reaching a drain timeout leaves any live target’s route and backing under its owner. Only the target’s own terminal completion settles it. Ignore unknown and retired tokens.
- Return queued completions before waiting. If the wait reports a non-idle error, return it on that call with zero completions.
- For shallow-handler correspondence, `next` must stay within the event and be called at most once. Every branch that skips it must discharge the continuation. Other wrappers need a separate proof. A suspended successor must own any bytes it retains, and a shared message view must have its capacity limited to its length before delegation.
