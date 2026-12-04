# Metatheory Projection

The local metatheory gives checkable laws for `urex` guidance.

## Key Identities

```text
bind(pure(v), f) = f(v)
bind(m, pure) equiv m when rightUnitAdmissible(m)
reify(reflect(expr)) ->* nf_Expr(expr)
canonical(expr) -> nf_Expr(expr) = expr
WF_S(P) => dual(dual(P)) equiv_mu_alpha P
MiddlewareIdentity.Left(m) = m
m.Left(MiddlewareIdentity) = m
a.Left(b).Left(c) = a.Left(b.Left(c))
```

## Runtime Laws

```text
wouldBlock_retry:
  outcome(step(route)) = wouldBlock
  => retain(retry_authority) /\ logical_work_remains_retryable
     /\ concrete_route(route) may_retire_or_rearm_by_resubmission

errMore_liveness:
  outcome(step(route)) = errMore
  => require(live_route_carrier) /\ retain(route_authority(route))

stream_more_liveness:
  StreamCompletion.More = true
  => live(route) /\ retain(route_authority(route))

terminal_release:
  terminal(outcome(step(route)))
  /\ (outcome(step(route)) = fail(e)
      => terminalPolicy(route,e,Pi,Phi))
  => release_once(Theta_owned_by(route))

route_determinism:
  token_route(token, gen) selects at_most_one_owner

poll_wait_error_delivery:
  queued_out > 0
  => return(queued_out, nil) /\ not(observe(ring_wait))

  queued_out = 0 /\ observe(nonidle_poll_wait_error(e))
  => return(0, e)

fd_retirement_order:
  retire(fd)
  => every_live_target(fd) has_its_terminal_CQE_consumed_before close(fd)
  /\ (connection(fd) /\ profile in {Framed, ByteStream}
      => every_accepted_cancel(fd) has_its_CQE_consumed_before close(fd))
  /\ synchronous_close(fd) completes_before fd_may_be_reused

cancel_target_split:
  cancel_CQE(token)
  => release_once(cancel_route_authority)
     /\ does_not_discharge(target_terminal_CQE(token))
     /\ retain_if_live(target_route_authority(token))
          until target_terminal_CQE(token)
     /\ not_recreate(retired_target_route_authority(token))

runtime_route_noninterference:
  route_table.lookup(token) = none
  => completion(token) is_not_dispatched

timer_retirement_order:
  remove(timer[g])
  => terminal(timer_read_route[g]) before close(timer.fd)

connection_affinity:
  dispatch_connection_effect(op, cc) => op.Conn = cc.Conn

runtime_start_affinity:
  successful_Start(ctx) => later_Start_does_not_replace(ctx)

listener_terminal_release:
  fatal_accept_rearm(listener) => close_once(listener) /\ remove(listener)

listener_retirement_order:
  retire(listener[g])
  => every_live_accept_route(listener[g]) is_terminal_before close(listener[g])

shutdown_drain_timeout:
  drain_timeout /\ live_targets != empty
  => not_release(target_backing_resources)
     /\ not_clear(target_routes)
     until each_target_terminal_CQE_is_consumed

bounded_copied_state:
  copied_per_connection_state
  => explicit_finite_resource_bound /\ explicit_overflow_policy

bounded_accepted_send_backlog:
  Runtime.Send_accepts(data)
  => finite_retained_data_bound /\ explicit_overload_policy

bounded_effect_input_queue:
  queueWhileWaiting(data, non_receive_effect)
  => finite_retained_data_bound /\ ordered_drain /\ explicit_overflow_policy

direct_effect_receive_payload_ownership:
  resumeRecv(borrowed(data_view)) /\ successor_suspension_survives_handler_call
  => successor_suspension_owns(independent_copy(data_view))
     /\ no_alias(successor_suspension,data_view)

message_boundary_capacity_isolation:
  delegateBoundary(message ++ suffix)
  => len(message_view) = cap(message_view)
     /\ no_write_reachability(message_view,suffix)

matched_framed_input:
  binding(block,offset) /\ 0 < received /\ prefix + consumed <= received
  /\ 0 <= payload_size <= consumed /\ valid_host_suffix
  => payload_span(block,offset+prefix+consumed-payload_size,offset+prefix+consumed)
     /\ reslice_limit = offset+prefix+consumed

framed_chunk_observation:
  admitted_live_decode /\ chunk_mode /\ observer_installed
  => (invokes_OnChunk iff
      (outcome in {ok,errMore} /\ (chunk.Begin \/ chunk.End \/ len(chunk.Data) > 0)))

framed_boundary_trace:
  same_decoder /\ consecutive_nonempty_visits /\ retained(consumed,payload,status)
  => all_prior_Begin_End_reconstructible_with_one_successor
     /\ at_most_one_unresolved_Begin_at_end
  known_frame_boundary /\ header_only_ErrMore_history
  => ambiguous_Begin_iff(cumulative_header_bytes in {1,3})

independent_framed_endpoints:
  fixed_tagged_history /\ all_local_choices_jointly_admissible
  /\ k_endpoints_with_two_possible_final_Begin_values
  => exactly(2^k, distinguishable_flag_histories)

framed_chunk_metadata:
  known_frame_boundary /\ equal_per_call(consumed,payload,status)
  => (equal_per_call(Begin,End,Length) iff equal_final_payload_debt)
  1 <= L <= 16384 /\ one_call(consumed=3,payload=0,status=errMore)
  => attainable_final_debts = {0,...,L}

framed_chunk_returns:
  chunk_mode /\ full_consumed_active_block /\ input_live /\ host_idle /\ blocks >= 2
  /\ valid_ticket_returns(R) /\ F(b) = live_tickets_initially_pinning(b)
  => (rotation_ready_after(R) iff exists eligible b, F(b) subset_of R)
  all_eligible_blocks_initially_pinned /\ all_return_subsets_permitted
  => minimal_ready_return_sets = {F(b) | eligible b}

assembled_input_provision:
  B = block_size > 1 /\ 0 < header_width < B /\ L = positive_payload_limit
  /\ M = outstanding_slots /\ S = 1 + ceil((L-1)/B)
  /\ append_until_full /\ reusable_generations /\ available_record_and_policy_credit
  => every_required_rotation_has_free_block(M*S)
     /\ byte_empty_padding_admits_disjoint_retained_payloads(M,S)

runtime_send_control_split:
  Runtime.Send(data) = wouldBlock_after_accept(copy(data))
  => runtime_owns_retry(copy(data)) /\ caller_does_not_resubmit(data)

runtime_binding_reachability:
  runtime_aware_node in accepted_handler_graph
  => reachable_via_public_binding_contract
```

## Adequacy Target

An adequacy claim requires a witness for each modeled step. The verification guide identifies the Go operations and tests for the cases it covers. [Go source checks](../notes/verification-boundary.md#current-source-correspondence)

For each modeled step, identify its runtime event and the token-table entry that routes it. Check the order of queued delivery and wait errors, the lifetime of in-flight targets, descriptor reuse after settlement and close, and suppression of completions for obsolete tokens. Show why a logical retry does not establish liveness of the old token.

For a shallow handler, show that `next` stays within the event, runs at most once, and is discharged on every skipped branch. Other host middleware needs a separate correspondence argument. Give concrete evidence for retained storage bounds, ownership of direct receive bytes in a successor, the capacity of a delegated message slice, the public handler binding path, and observation of runtime state without changing it.
