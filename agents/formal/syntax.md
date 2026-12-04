# Syntax Projection

Local syntax used by `urex` formal guidance.

## Value and Resource Types

```text
tau_urex ::=
    Conn | Listener | RuntimeOptions | Handler | Middleware
  | ReadPool | Participants[A] | Participant[A]
  | ConnContext | RuntimeWorld | Token
  | RouteGeneration | RouteID | RuntimeRouteEntry
  | Result | Completion | CQEResult | StreamCompletion[CQEResult]
  | ReqExpr[ConnContext] | RuleExpr[ConnContext] | ProtocolError
  | Eff[A] | Expr[A] | Endpoint | SuspensionView[ConnContext,A]
  | R[kappa] | Shadow[kappa]

kappa_urex ::=
    Fd | ListenerFd | Ring | Token[Ring] | Route | Timer
  | ReadBuf | AcceptedSendBuf | BufReg | Endpoint | Suspension

RouteKind ::= accept | recv | send | connect | timer_read | cancel

RouteID = Token x RouteGeneration
RuntimeRouteEntry = Token x RouteKind x Fd
```

## Operation Row

```text
backend_one_shot_Delta ::=
    NopOp
  | AcceptOp
  | ConnectOp
  | ReadOp | WriteOp | ReadVOp | WriteVOp | ReadFixedOp | WriteFixedOp
  | ReceiveOp | SendOp
  | ReceiveMsgOp | SendMsgOp
  | CloseOp | ShutdownOp | CancelOp
  | TimeoutOp | LinkTimeoutOp
  | BindOp | ListenOp
  | SpliceOp | TeeOp | SyncOp | OpenAtOp
  | PollAddOp | PollRemoveOp

stream_backend_Delta ::=
    AcceptMultiShotOp
  | ReceiveMultiShotOp

connection_effect_Delta ::=
    SendDataOp
  | RecvDataOp
  | CloseConnOp
  | kont.Throw[ProtocolError]

connection_acquisition_effect_Delta ::=
    DialOp
  | AcceptConnOp

runtime_policy_Delta ::=
    EffectStep
  | SessionStep
  | handler_event
  | timer_policy
  | begin_resource_close
  | settle_inflight_target
  | synchronous_fd_close

Delta_urex =
  backend_one_shot_Delta
  + stream_backend_Delta
  + connection_effect_Delta
  + connection_acquisition_effect_Delta
  + runtime_policy_Delta
```

`PollRemoveOp` is an exported low-level operation. Its target is the original poll request’s `user_data` token. File-descriptor cancellation uses a separate operation.

Started on `HandleAccept`, the connection-scoped bridge accepts `SendDataOp`, `RecvDataOp`, `CloseConnOp`, and `ThrowProtocol` (`kont.Throw[ProtocolError]`) for its ambient `ConnContext.Conn`. Dial and accept acquire connections and require a different interpreter.

## Context and Observation Forms

```text
chi_urex ::=
    ConnContext
  | ConnReqExpr
  | RuntimeWorld
  | StepIndex
  | Relation[RuntimeWorld,A]
  | SuspensionView[ConnContext,A]

P_urex ::=
    CQE(result, flags, user_data)
  | CQEResult(raw_result, optional(buffer_id, buffer_group, buffer_more))
  | HandlerEvent(code, conn, payload)
  | RuntimeWorldSnapshot
  | RuleReport

Obs_urex[E] = P_urex x Ctrl[E]
```

## Syntax Boundary

Map every Go-facing term to an existing API and define each derived term here. Tie context to the `cove` interfaces and runner terms to backend or runtime evidence. A selected-buffer completion must keep its buffer identity. Each shared-ring completion has one owning poller and each routed event needs the evidence attached to its token.

Bound accepted copies. A successor suspension owns surviving receive data and a shared message slice ends at its capacity boundary before the next message. Settle targets before retiring descriptors and before descriptor reuse after close. Expose every runtime-aware handler node through the public binding contract. Payload codecs belong to the application protocol.
