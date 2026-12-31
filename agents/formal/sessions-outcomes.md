# Sessions and Outcomes Projection

`urex` carries session workflow control and endpoint outcomes without becoming a wire-protocol codec.

## Session Duality

These are abstract laws for an explicit protocol term. `sess` supplies the endpoint transport and operation polarity, but it does not expose a protocol AST or a duality checker. Duality and post-`Close` terminality remain caller or downstream protocol-tool obligations. Recursive terms must first satisfy [`wf_rec`](guardedness-contractivity.md).

```text
dual(Send[T]; P)       = Recv[T]; dual(P)
dual(Recv[T]; P)       = Send[T]; dual(P)
dual(Select{l:P_l})    = Offer{l:dual(P_l)}
dual(Offer{l:P_l})     = Select{l:dual(P_l)}
dual(Close)            = Close
dual(End)              = End
dual(X)                = X
dual(mu X. P)          = mu X. dual(P)

WF_S(P) => dual(dual(P)) equiv_mu_alpha P
```

`equiv_mu_alpha` is equivalence up to alpha-renaming and guarded recursive unfolding; it is not raw syntactic equality.

## Outcome Carrier

Here the live route in the `errMore` case belongs to the native completion model. An endpoint transport and a [workflow frame](../../spec/service.md#resuming-a-finite-workflow) each interpret outcomes at their own boundary.

```text
Ctrl[E] = {ok, wouldBlock, errMore} + fail(E)
Obs[P,E] = P x Ctrl[E]

Ctrl_sessTransport = {ok, wouldBlock}
errMore notin Ctrl_sessTransport

ok         -> completed boundary
wouldBlock -> retry authority preserved; logical work remains retryable
errMore    -> live route carrier retained; successor observation expected
fail(e)    -> failure control; terminal release only when
              terminalPolicy(route,e,Pi,Phi)
```

The product keeps progress or acceptance evidence separate from control. Thus `Runtime.Send` can accept and copy a logical send while returning `wouldBlock` as a backpressure hint. Runtime policy owns retry of that copy; caller retry would duplicate the logical send. A concrete one-shot retry starts another submission. For a stream, `StreamCompletion.More` keeps the existing route live.

`StreamCompletion.EventErr` is payload evidence, not `fail(error)`. It may coexist with `More=true`; only `More` decides stream-route liveness. At the `sess` transport boundary, `nil` and `iox.ErrWouldBlock` are the admitted outcomes. `iox.ErrMore` is an unexpected dispatcher failure there, not session progress.

## urex Constraints

`SessionMiddleware` and `SessionHandler` advance a role on socket events or an explicit wake for its peer. The application maps `sess.Send` and `sess.Recv` to any required wire exchange. Preserve all outer runtime control cases and the payload/control pair. The session transport itself admits success and `wouldBlock`.

An [observation](../../session_observation.go) is local to one role. It leaves both endpoint queues unchanged. A hold preserves the pending read. A refusal ends the role without sending a message to its peer. The application must arrange cleanup for a peer that would otherwise keep waiting. [First decisive attempt](../../proofs/README.md#local-session-reads)

Initial stepping and successful resumption can run application code. A fresh suspension requires the original live admission before guard evaluation and again after approval. A blocked attempt retains the same suspension and context until retry or discard.

The caller or a protocol tool supplies duality evidence. Both recursive protocols must satisfy `wf_rec`, and taking the dual twice must return the original up to renaming bound variables and unfolding guarded recursion.
