# Formal Properties Projection

Property closure for the local `urex` formal system.

These properties are proof obligations for the model. To claim one for a Go operation, identify the implementation and the check that covers it. [Go source checks](../notes/verification-boundary.md#current-source-correspondence)

## Well-Formedness

```text
WF_urex(J_urex) iff
  row(Delta)
  /\ affine(Theta)
  /\ modal(chi)
  /\ workflow(Sigma)
  /\ (recursive(Sigma) => scoped_guarded_contractive(Sigma))
  /\ runner(Mu)
  /\ temporal(Phi)
  /\ policy(Pi)
  /\ control(Ctrl[E])
  /\ pairwise_disjoint(Delta,Theta,chi,Mu)
  /\ policy_independent(Pi,Sigma,Phi)
  /\ Obs[P,E] = P x Ctrl[E]
  /\ Obs_not_embedded_in_J_urex
  /\ ok != wouldBlock
  /\ ok != errMore
  /\ wouldBlock != errMore
```

## Preservation

A step must preserve the source operation and its outcome case. Account for every owned resource through retention, transfer or exactly-once release. Keep the stream generation while its route is live. Retain each target until its terminal CQE and each descriptor until synchronous close. This includes a listener’s accept routes, backing held across a drain timeout, and protection against descriptor reuse and events from obsolete tokens.

Preserve queue-first delivery and the zero-completion wait-error rule, retained-data bounds, `ReadPool` borrow lifetimes, separate collection and element ownership for `Participants`, and the goroutine that owns runtime lifecycle operations. A successor suspension owns retained receive data. A delegated slice ends at the message boundary even when it shares storage. Every runtime-aware handler remains reachable for binding. Runner observations may justify a transition only within the authority granted by the source term.

## Progress

At a given frontier, a computation must be in one of these cases. It has completed, it is suspended on a visible operation, it can retry on `wouldBlock`, it expects a successor on `errMore`, it has a live stream route, or it has reached an explicit failure. A progress argument must identify which case applies.

## Impossibility

- Retry authority alone establishes neither terminality nor a live concrete token. A live `errMore` frontier requires its own outcome case. A payload error is an observation. Releasing resources on `fail(error)` needs the applicable terminal policy.
- A `RuntimeWorld` observation describes state. Scheduling, resource ownership and wire encoding each need their own authority. A `ConnReqExpr` checks context and CQE flags describe a completion.
- Closing an fd, receiving a cancellation acknowledgment or exhausting a drain timeout cannot settle a live target. Keep its backing until settlement, ignore obsolete tokens, and deliver queued completions before waiting.
- A host-only wrapper requires its own proof of shallow-handler correspondence. A concurrent `Participants` collection gives each element its own access contract. A `ReadPool` borrow expires at `Release`. A suspension that outlives `HandleData` must own the retained bytes. A delegated message slice must protect the undispatched suffix.

## Closure

A correctness argument must establish well-formedness, preservation and progress together and respect each limit above. These are obligations on a proposed interpretation.
