# Coeffects and Runtime Projection

`urex` uses explicit context and runtime observation terms; it does not hide runner authority inside context.

## Context Plane

The context `chi` consists of `ConnContext`, requirements (`ConnReqExpr`, `ConnRule`), `RuntimeWorld` snapshots and step indices. `world.Preorder[RuntimeWorld]` and `world.Relation[RuntimeWorld,A]` express how observations relate across worlds.

## Runner Plane

The runner state `Mu` covers backend submission, completion decoding and storage, the token, stream and runtime route tables, the order of polling queued results, and finalization.

The poller returns completions already queued for its surface before waiting on the ring. A wait error therefore comes back on a call with no deliverable output.

## CQE Bridge

```text
rawCQEOutcome(cqe) =
  if cqe.res >= 0 /\ not hasMore(cqe.flags) then ok
  else if cqe.res >= 0 /\ hasMore(cqe.flags) then errMore
  else if errno(cqe.res) == EAGAIN then wouldBlock
  else fail(errno(cqe.res))

streamCQEObservation(cqe) =
  StreamCompletion.More = hasMore(cqe.flags)
  /\ StreamCompletion.HasValue = (cqe.res >= 0 \/ hasBuffer(cqe.flags))
  /\ StreamCompletion.Value = CQEResult(cqe) when HasValue
  /\ StreamCompletion.EventErr =
       if cqe.res < 0 /\ errno(cqe.res) == EAGAIN then payloadWouldBlock
       else if cqe.res < 0 then payloadFail(errno(cqe.res))
       else noPayloadError

selectedBufferObservation(cqe) =
  CQEResult.Res = cqe.res
  /\ CQEResult.BufID = selected_buffer_id(cqe.flags)
  /\ CQEResult.BufGroup = submitted_buffer_group(cqe.user_data)
  /\ CQEResult.BufferMore = hasBufferMore(cqe.flags)

sharedRingObservation(cqe) =
  completion_owner(cqe.user_data)
  -> one_shot | stream | stream_control
  -> owning_poll_surface_or_bounded_foreign_queue
```

## Separation Law

```text
D_run_urex :
  runtime_memory ; chi_context
  |-_Mu stepObserve(chi_context, completion_input)
  ⇓ frontier ; runtime_memory'

D_route_urex :
  routedFrontier(frontier, readOnly(Theta), Phi, Pi)

routeEvidence(D_run_urex, D_route_urex) : R_out
q_out : R_out -> Ctrl[E]
```

`ConnReqExpr` refines the context `chi`, and `RuntimeWorld` supplies a contextual observation. `D_run_urex` produces a frontier from concrete completions in `Mu`. `D_route_urex` routes that frontier using read-only ownership evidence, temporal obligations and policy. Their evidence supplies `R_out`, which `q_out` maps to `Ctrl[E]`. Route ownership stays with the runner. The source operation retains its own signature.

`StreamCompletion.More` describes route liveness. `CQEResult` preserves selected-buffer identity and `BufferMore` describes buffer consumption. `EventErr` is part of the payload and may report `wouldBlock` on either a live or a terminal route. The runner owns shared-ring delivery, returns queued results before waiting, and reports a non-idle wait error on that call with zero results. Establish terminality using `Phi`, `Pi` and the routed frontier before releasing resources.

`RuntimeWorld` is useful for tests and reasoning because it observes runtime sets. It never schedules, dispatches, or owns a resource.
