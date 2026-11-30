# Modeling Vocabulary Projection

Use this order when modeling `urex` tasks.

1. Identify value types and API assumptions (`Gamma`), the computation (`Eff`, `Expr` or a runtime event) and any session protocol.
2. List the operations (`Delta`) and the resources they use or transfer (`Theta`). Give the current context (`chi`) and the session frontier (`Sigma`) where applicable.
3. Identify the runner and finalization state (`Mu`) and the temporal and release obligations (`Phi`).
4. List the control outcomes, derive `Obs` by pairing the payload with `Ctrl`, and specify the merge policy (`Pi`). State what would validate the mapping.

## Local Symbols

| Symbol | Local meaning |
|--------|---------------|
| `Gamma` | Go values, handlers, middleware, options, operation values, and state-collection values |
| `Delta` | Operation demand and handler coverage |
| `Theta` | Owned fd, buffer, token, timer, endpoint, or route authority |
| `chi` | Explicit context, requirement, or runtime-world observation |
| `Sigma` | Session role-local workflow state and protocol frontier |
| `Mu` | Concrete runner evidence, completion frontier, and finalization state |
| `Phi` | Temporal, liveness, and release obligations |
| `Ctrl[E]` | `ok`, `wouldBlock`, `errMore`, and `fail(E)` control outcomes |
| `Obs[P,E]` | Derived payload-control product `P x Ctrl[E]` |
| `Pi` | Explicit outcome-merge policy |
| `g_route` | `takt.RouteID` generation distinguishing reuse of one stream token |
