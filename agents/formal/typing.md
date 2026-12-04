# Typing Projection

Typing for `urex` keeps operation demand, ownership, context, and runner evidence separate.

## Core Shape

```text
Gamma | Theta |- action @ route : Result | Delta -> Theta'
```

## Representative Rules

```text
Gamma | Theta(fd,buf) |- ReceiveOp(fd,buf) @ route : Completion
  | {ReceiveOp} -> Theta(fd,buf,route)

Gamma | Theta(route) |- complete(route,cqe) @ route : Completion
  | {ReceiveOp} -> Theta'
```

```text
Gamma | Theta(route,selected_buffer_group)
  |- complete(route,cqe[BUFFER]) @ Backend : Completion[Value:CQEResult]
  | {ReceiveOp} -> Theta(buffer_identity(cqe.flags), raw_result(cqe.res))

Gamma | Theta(stream_route,selected_buffer_group)
  |- complete(stream_route,cqe) @ StreamBackend : StreamCompletion[CQEResult]
  | {ReceiveMultiShotOp} -> Theta(stream_route_or_retired)
  where route_live iff StreamCompletion.More
        /\ buffer_partial iff CQEResult.BufferMore
```

```text
Gamma | Theta(route_token) |- CancelOp(Target = route_token) @ Backend : Completion
  | {CancelOp} -> Theta(route_token_pending_cancel)

Gamma | Theta(route_token) |- PollRemoveOp(Target = route_token) @ Backend : Completion
  | {PollRemoveOp} -> Theta(route_token_pending_remove)
  where target_matches(old_user_data(route_token))
```

```text
Gamma | Theta(cancel_route, target_route?)
  |- complete(cancel_route, cancel_CQE) @ runner : Completion
  | {CancelOp} -> Theta(target_route?)
  where runner in {Backend, StreamBackend, Runtime}
        /\ release_once(cancel_route)
        /\ retain_if_live(target_route) until target_terminal_CQE(target_route)
        /\ not_recreate(retired_target_route)
```

```text
Gamma | Theta(fd, live_targets(fd)) |- beginClose(fd) @ Runtime : Unit
  | {begin_resource_close} -> Theta(fd, closing(fd), live_targets(fd))

Gamma | Theta(fd, closing(fd), live_targets(fd))
  |- settle(live_targets(fd)) @ Runtime : Unit
  | {settle_inflight_target} -> Theta(fd, closing(fd))
  where all_target_terminal_CQEs_consumed(fd)

Gamma | Theta(fd, closing(fd)) |- close(fd) @ Runtime : Unit
  | {synchronous_fd_close} -> Theta_without(fd)
  where all_target_terminal_CQEs_consumed(fd)
        /\ ((connection(fd) /\ profile in {Framed, ByteStream})
            => all_accepted_cancel_CQEs_consumed(fd))
```

```text
Gamma | Theta(conn,suspension) |- ConnectionOp(Conn = conn) @ EffHandler : Result
  | {SendDataOp | RecvDataOp | CloseConnOp} -> Theta'
  where conn = ambient_ConnContext.Conn

Gamma | Theta(conn,admission,suspension)
  |- kont.Throw[ProtocolError](ProtocolError{Conn = target, Err = err}) @ EffHandler : Unit
  | {kont.Throw[ProtocolError]} -> Theta'
  where Runtime is bound /\ conn = ambient_ConnContext.Conn
        /\ discard(suspension)
        /\ (target = conn => report(&ProtocolError{Conn = conn, Err = err}))
        /\ (target != conn => report(ErrConnectionAffinity))
        /\ (request_close(conn) iff still_open_after_report(conn, admission))
```

```text
Gamma | Theta(runtime_read_buffer,suspension)
  |- resumeRecv(borrowed(data_view)) @ EffHandler : Result
  | {RecvDataOp} -> Theta'
  where successor_suspension_survives_handler_call
        => owned_copy(data_view) in Theta'
           /\ no_alias(successor_suspension,data_view)
```

```text
Gamma | Theta(read_pool_slot(conn))
  |- ReadPool.Buffer(conn) @ owner_g : Shadow[ReadBuf]
  | {} -> Theta(read_pool_slot(conn))
  where borrow_scope = until(ReadPool.Release(conn))
        /\ all_ReadPool_operations_require(owner_g)

Gamma(Participants[T]) | Theta
  |- collection_method @ any_g : Result
  | {} -> Theta
  where collection_membership_is_shard_synchronized
        /\ returned(Participant[T]) requires event_loop_owner_for_access
        /\ ForEach_callback does_not_reenter(same_collection)
```

`ForEach` holds one shard through its visitor calls. It releases that shard before visiting the next one, returning early or propagating a visitor panic.

```text
rawCQEOutcome(cqe) = wouldBlock
------------------------------------------
retain(retry_authority) /\ logical_work_remains_retryable
/\ concrete_route(route) may_retire_or_rearm_by_resubmission
```

```text
rawCQEOutcome(cqe) = errMore
------------------------------------------
require(live_route_carrier)
/\ retain(route_authority(route)) /\ live_frontier(route)
```

```text
StreamCompletion.More = true
------------------------------------------
retain(route_authority(route)) /\ live_route(route)
```

```text
completion_owner(cqe) = foreign_surface
------------------------------------------
retain(cqe, bounded_foreign_queue) /\ require(other_poll_surface_progress)
```

```text
queued_out > 0
------------------------------------------
return(queued_out, nil) /\ not(observe(ring_wait))
```

```text
queued_out = 0 /\ observe(nonidle_poll_wait_error(e))
------------------------------------------
return(0, e) /\ no_pending_poll_error_state
```

```text
terminal(rawCQEOutcome(cqe))
/\ (rawCQEOutcome(cqe) = fail(e)
    => terminalPolicy(route,e,Pi,Phi))
------------------------------------------
release_once(Theta_owned_by(route)) /\ retire(route)
```

An accepted cancellation can still hold the retired target’s request context. The owner returns that context after consuming both the target’s terminal completion and the last cancellation reply that names it. [Ownership laws](../refs/resource-ownership.md#ownership-laws)

## Typing Obligations

- Give every operation in `Delta` a handler or runner case. Consume, return or release each authority in `Theta` exactly once. A context check grants no new resource authority. Each connection effect must target its ambient connection.
- Track each one-shot retry under the token returned at admission. The runtime retries its accepted copy when `Runtime.Send` returns `iox.ErrWouldBlock` under submission pressure. Interpreting a CQE as `errMore` requires a live native route. `StreamCompletion.More` establishes route liveness. Preserve the selected buffer’s identity and use `BufferMore` only for its consumption state.
- A poller retains foreign completions for the owning surface. Return queued results before waiting. Return any observed non-idle wait error with zero completions.
- Cancellation settles its own request. A late cancel CQE cannot recreate a retired target. Keep the target and its backing until its terminal CQE, including after drain timeout. Settle accept routes before closing a listener. Wait for settlement and synchronous close before descriptor reuse. Unknown and retired tokens cannot authorize events. `PollRemoveOp` identifies a poll by token.
- Bound the accepted send backlog and the effect input queue. Own any direct receive retained by a successor. Cap each delegated message slice at its length. A `ReadPool.Buffer` borrow ends at `Release`, and pool operations share one owner. `Participants` synchronizes access to membership. The event loop owns each returned `Participant`. A `ForEach` callback must avoid reentering the collection.
- Keep lifecycle operations on the owning goroutine, make runtime-aware nodes reachable for binding, and require terminal policy evidence before releasing a route’s resources.
