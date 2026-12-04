# Target Mapping Projection

Target artifacts must preserve the local `urex` formal terms.

## Go Mapping

```text
Eff[A]             -> kont.Eff[A]
Expr[A]            -> kont.Expr[A]
Ctrl[error]        -> nil | iox.ErrWouldBlock | iox.ErrMore | error
Ctrl_sessTransport -> nil | iox.ErrWouldBlock
R[Fd]              -> iofd.FD
R[Ring]            -> *uring.Uring
Shadow[Ring]       -> uring.CQEView
CQEResult          -> urex.CQEResult
Mu                 -> CQE, token-route, cancellation, completion-owner evidence,
                      queue-first poll order, and immediate zero-output
                      wait-error evidence
```

The target has no pending poll-error state. Queued output is returned first, and a wait error is delivered immediately only when the current call has no output.

## Mapping Invariants

Preserve the meaning of the operation, its outcomes and effects, resource ownership, and the boundary at which the runner takes over. Keep selected-buffer identity and the owning poller identifiable on a shared ring. State the bounds on the target’s costs.

The protocol maps actions to payload bytes. Both peers must also implement the framing of the selected transport. [Cross-target wire contract](cross-target-parity.md#local-boundary)
