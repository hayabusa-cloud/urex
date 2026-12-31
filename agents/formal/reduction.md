# Reduction Projection

Reduction describes how `urex` observations become endpoint-visible outcomes.

These rules define the model’s behavior. Check each reduction claimed for Go against the operation that implements it. [Outcome and route control](../notes/verification-boundary.md#outcome-and-route-control)

## Outcome Reduction

```text
match_o ok         {ok -> a; wb -> b; errMore -> c; fail -> d} = a
match_o wouldBlock {ok -> a; wb -> b; errMore -> c; fail -> d} = b
match_o errMore    {ok -> a; wb -> b; errMore -> c; fail -> d} = c
match_o fail(e)    {ok -> a; wb -> b; errMore -> c; fail -> d} = d(e)
```

## Route Reduction

```text
submit(action, token, gen) -> route(token, gen, action)

cancel(PollAddOp_route(token)) via CancelOp(Target=token)
  -> terminal_cancel_observation_or_cancel_result

PollRemoveOp(Target)
  -> poll_remove(old_user_data = Target)

public_poll.accept_control(c, t) -> borrow_identity(c, t)
public_poll.consume_terminal(c) -> discharge(borrow_identity(c, t))
  when c is a control naming t
public_poll.recycle(t) requires
  consumed_terminal(t) /\ no_outstanding_identity_borrows(t)

complete(cancel_route(cancel_token,target_token), cancel_CQE)
  -> retire(cancel_route(cancel_token,target_token))
  /\ release_once(cancel_route_authority(cancel_token))
  /\ retain_if_live(target_route_authority(target_token))
       until target_terminal_CQE(target_token)
  /\ not_recreate(retired_target_route_authority(target_token))

complete(route, cqe) where rawCQEOutcome(cqe)=wouldBlock
  -> retire(route) when !hasMore(cqe)
  /\ retain(retry_authority)
  /\ caller_retry_or_runner_rearm(new_submission)
  /\ logical_work_remains_retryable

complete(route, cqe) where rawCQEOutcome(cqe)=errMore
  -> require(live_route_carrier)
  /\ preserve(route) /\ emit(progress_frontier)

streamComplete(route, cqe) where streamCQEObservation(cqe).More=true
  -> preserve(route) /\ emit(route_liveness_frontier)

streamComplete(route, cqe) where streamCQEObservation(cqe).More=false
  -> retire(route)

streamComplete(route, cqe) where streamCQEObservation(cqe).EventErr=e
  -> emit(payload_error(e))
  /\ route_liveness_decided_only_by(streamCQEObservation(cqe).More)

complete(route, cqe)
  -> emit(Completion(token, CQEResult(raw_res, HasBuffer, BufID, BufGroup, BufferMore), outcome))
  /\ selected_buffer_fields_qualified_by(HasBuffer)

poll(surface, cqe) where completionOwner(cqe) != surface
  -> enqueue(bounded_foreign_queue(surface), cqe)
  /\ emit_no_completion_on(surface)
  /\ require(owner_surface_progress)

complete(route, cqe)
  where terminal(rawCQEOutcome(cqe))
    /\ (rawCQEOutcome(cqe) = fail(e)
        => terminalPolicy(route,e,Pi,Phi))
  -> retire(route) /\ release_once(Theta_owned_by(route))
```

## Poll Error Reduction

```text
poll(surface) where queued_out > 0
  -> emit(queued_out, nil)
  /\ not(observe(ring_wait(surface)))

poll(surface) where queued_out = 0 /\ observe(nonidle_poll_wait_error(e))
  -> emit(0, e)
  /\ no_pending_poll_error_state
```

## Idle Wait Reduction

```text
owner_loop(noProgress, !spin.WillYield)
  -> spin.Once / preserve(resource_and_session_frontiers)

owner_loop(noProgress, spin.WillYield)
  -> iox.Backoff.Wait / preserve(resource_and_session_frontiers)

owner_loop(progress)
  -> spin.Reset -> iox.Backoff.Reset
```

The owner loops are `Runtime.Run` and shutdown draining. Spin state remains at its first would-yield boundary until progress; sustained idleness cannot restart the pause phase. Waiting carries no completion or resource-release authority. Caller-driven `Runtime.Poll` does not perform these wait steps.

## Resource Retirement Reduction

```text
external_Close(conn) where dispatch_idle
  -> acquire_dispatch -> disconnectConn(conn) -> finish_dispatch

nested_Close(conn) where dispatch_active
  -> disconnectConn(conn) / preserve_outer_dispatch_owner

admitted_ListenFD(listener) where dispatch_idle
  -> acquire_dispatch -> HandleListen(listener) -> finish_dispatch
  -> return_admission_success

external_RemoveTimer(id) where dispatch_idle
  -> acquire_dispatch -> retire_timer(id) -> finish_dispatch

nested_ListenFD_or_RemoveTimer where dispatch_active
  -> perform_operation / preserve_outer_dispatch_owner

external_PacketAttempt_Cancel where dispatch_idle /\ logical_result_unfinished
  -> fix_logical_result -> acquire_dispatch -> OnAttempt -> finish_dispatch
  -> return_cancellation_success

nested_PacketAttempt_Cancel
  where dispatch_active_or_shutdown_active /\ logical_result_unfinished
  -> fix_logical_result -> OnAttempt / preserve_outer_dispatch_owner

accepted_PacketAttempt_Cancel where deferred_shutdown_fails(error)
  -> HandleError(error) / retain_cancellation_success
  /\ (incomplete_drain -> retain_Runtime_retry_authority)

external_native_end_notice_or_policy_failure where dispatch_idle
  -> acquire_dispatch -> preserve_policy_depth -> callbacks_and_close_actions
  -> release_policy_depth -> finish_dispatch / preserve_operation_result

nested_native_end_notice_or_policy_failure
  -> callbacks_and_close_actions / preserve_outer_dispatch_owner

Inbox_Take(last_message_after_EOF)
  -> transfer_message -> native_end_notice -> return_message
  where callback_requested_shutdown_cannot_revoke(message)
        /\ retained_message_can_require_shutdown_retry_after_Return

admitted_ListenFD where deferred_shutdown_fails(error)
  -> HandleError(error) / retain_admission_success
  /\ (incomplete_drain -> retain_Runtime_retry_authority)

ListenAndServe where HandleListen requested shutdown
  -> finish_dispatch -> return_shutdown_result
  /\ (incomplete_drain -> return_ShutdownError_with_Runtime)

Poll where not_started
  -> fail(ErrNotStarted)

Poll where started /\ dispatch_active
  -> wouldBlock / no_nested_completion_dispatch

Shutdown where dispatch_active
  -> record_stop_request / wouldBlock

finish_poll_dispatch where stop_requested
  -> return_from_all_callbacks -> release_dispatch -> begin_retirement
  -> at_most_one_drain_round / return_progress_or_error

Poll where callback_requested_retirement_pending
  -> at_most_one_drain_round
  -> ok on progress | wouldBlock on idle debt | fail(e) on drain error
  where terminal_release_is_progress / next_Poll = fail(ErrClosed)

finish_nonpoll_dispatch where stop_requested
  -> return_from_all_callbacks -> release_dispatch -> shutdown
  -> return_joined_dispatch_and_shutdown_errors

beginClose(fd)
  -> mark_closing(fd) /\ stop_new_submissions(fd)

for each route(token) in live_targets(fd):
  cancel_or_policy_drain(route(token))
  -> await(target_terminal_CQE(token))

closing_connection(fd) /\ all_target_terminal_CQEs_consumed(fd)
  /\ (profile in {Framed, ByteStream} => all_accepted_cancel_CQEs_consumed(fd))
  -> synchronous_close_once(fd)
  -> emit(HandleClose(fd))

removeTimer(timer[g])
  -> disarm(timer[g])
  -> cancel(timer_read_route[g])
  -> await(target_terminal_CQE(timer_read_route[g]))
  -> close(timer.fd) /\ release_once(timer[g])

retireListener(listener[g])
  -> stop_new_accept_arms(listener[g])
  -> cancel_or_policy_drain(live_accept_routes(listener[g]))
  -> await(each_target_terminal_CQE(live_accept_routes(listener[g])))
  -> close(listener.fd) /\ release_once(listener[g])

dispatch(accept_CQE(listener, fd, more)) where fd >= 0 /\ runtime_stopping
  -> close(fd) /\ no_connection_admission(fd) /\ no_connection_callbacks(fd)

drainTimeout(live_routes)
  -> retain(live_routes, outstanding_request_backing)
  -> resume_drain_on_owner_retry

target_terminal_CQE_consumed(token) /\ every_accepted_cancel_naming(token) is settled
  -> return_target_request_context_once(token)

complete(route(token), cqe) where route_table.lookup(token) = none
  -> no_runtime_dispatch /\ recycle_completion_memory_when_terminal
```

## Handler Reduction

```text
host_middleware(next,event)
  -> callsNext = n where n >= 0
  -> tail_after_next_not_rewrapped_by_current_middleware

affine_middleware(next,event)
  -> callsNext <= 1
  /\ noEscape(next)
  /\ (callsNext = 0 -> zeroCallDischarge(m,event,next))
  -> source_shallow_handler_correspondence

host_only_middleware(next,event)
  -> no_source_handler_correspondence_without_separate_proof

delegateBoundary(message ++ suffix)
  -> next(message_view)
  where len(message_view) = cap(message_view) = len(message)
        /\ no_write_reachability(message_view,suffix)
```

## Effect Input Reduction

```text
resumeRecv(borrowed(data_view))
  -> complete_before_handler_return
  \/ (copy(data_view)
      -> successor_suspension(owned_copy(data_view))
         /\ no_alias(successor_suspension,data_view))

takeReply(s, context, k, x)
  -> table[s] = (context, no_wait, queue), owner = (k, x)
  -> check_guard(context)
  -> discard(k) if retired
     or abort on rejection
     or resume(k, x) if still authorized

queueWhileWaiting(data_view, non_receive_effect or reply_in_progress)
  -> enqueue_bounded(copy(data_view))
  -> drain_in_arrival_order_when_receive_authority_returns

stepEffects(cc, kont.Throw[ProtocolError](pe)) where pe.Conn = cc.Conn
  -> abort(cc, &pe, close_ambient)

stepEffects(cc, op) where op in {SendDataOp, RecvDataOp, CloseConnOp, kont.Throw[ProtocolError]}
                     /\ connection_operand(op) != cc.Conn
  -> abort(cc, ErrConnectionAffinity, close_ambient)

stepEffects(cc, op) where op not in {SendDataOp, RecvDataOp, CloseConnOp, kont.Throw[ProtocolError]}
  -> abort(cc, ErrUnsupportedEffect, close_ambient)

abort(cc, err, close_ambient) on a bound Runtime
  -> save(conn = cc.Conn, a = cc.admission)
  -> retire_wait(cc) -> release_queue(cc) -> discard_any_pending_suspension
  -> HandleError(err)
  -> if still_open(conn, a) then request_close(conn) else done
```

## Preservation

- Keep `ok`, `wouldBlock` and `errMore` distinct. A one-shot retry uses the token returned by its own submission. Keep a live stream route’s generation, use `More` for route liveness, and preserve `EventErr`, selected-buffer identity and `BufferMore` as independent data. An error in the payload is distinct from poll failure.
- Return foreign completions to their owning surface. Deliver queued results before waiting and report an observed non-idle wait error with zero completions.
- Retire cancellation and target routes independently. A late cancellation cannot recreate its target. Keep target authority and backing through timeouts until the terminal target CQE. Settle accepts before closing a listener and all targets before fd retirement. Reuse the fd only after close. Ignore unknown or retired tokens. `PollRemoveOp` names the target by token.
- Preserve affine ownership in `Theta`. A shallow handler must discharge its continuation even on the branch that skips `next`. General host wrappers keep their own calling rules. Own any receive bytes kept by a successor suspension and restrict delegated message slices to their message.
