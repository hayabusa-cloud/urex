# Compilation Projection

Compilation maps terms in the formal model to operations in the `urex` Go API.

## Type Mapping

```text
Eff[A]                  -> kont.Eff[A]
Expr[A]                 -> kont.Expr[A]
ReqExpr[ConnContext]    -> cove.ReqExpr[ConnContext]
SuspensionView[C,A]     -> cove.SuspensionView[C,A]
Ctrl[error]             -> nil | iox.ErrWouldBlock | iox.ErrMore | error
Ctrl_sessTransport      -> nil | iox.ErrWouldBlock
R[Fd]                   -> iofd.FD
R[Ring]                 -> *uring.Uring
Shadow[Ring]            -> uring.CQEView
Completion             -> urex.Completion
CQEResult               -> urex.CQEResult
interpreter_adapter     -> urex.LoopBackend (explicit value materialization)
Mu                      -> CQE, token-route, cancellation, completion-owner state,
                           queue-first poll order, and immediate zero-output
                           wait-error delivery in Backend | StreamBackend | Runtime
```

No pending poll-error state is compiled. Queued output is returned before another wait, and a wait error is returned immediately only from a zero-output call.

## Surface Mapping

```text
submit(one_shot)      -> Backend.Submit
poll(one_shot)        -> Backend.Poll
subscribe(stream)     -> StreamBackend.Subscribe
poll(stream)          -> StreamBackend.Poll
observe(wait_error)    -> immediate return(0, error) after queued output is absent
cancel(stream)        -> StreamBackend.Cancel
retire(runtime_fd)    -> settle live target tokens, then Runtime close path
remove(runtime_timer) -> cancel and settle timer read, then timer fd close
stream_liveness       -> takt.StreamCompletion.More
selected_buffer_fact  -> urex.CQEResult
buffer_consumption    -> urex.CQEResult.BufferMore
stream_payload_error  -> takt.StreamCompletion.EventErr
dispatch(event)       -> Handler methods
wrap(handler)         -> Middleware
step(effect)          -> EffHandler | EffMiddleware
step(session)         -> SessionHandler | SessionMiddleware
observe(world)        -> RuntimeWorld snapshot or guard check
```

`iox.ErrMore` is not a `sess` transport result. It remains available at outer `urex` and `takt` outcome boundaries that carry a live successor frontier.

## Forbidden Compilations

- Preserve each outcome and its retry owner. Track each one-shot retry by the token its submission returns. The caller must leave an accepted `Runtime.Send` with the runtime even when it reports `iox.ErrWouldBlock`.
- Keep context explicit, finalization with the runner, payload encoding with the protocol and SQE/CQE encoding with `uring`. Claim terminal settlement only with route or `Phi` evidence.
- Retain live targets and their backing through descriptor close requests, cancellation acknowledgments and drain timeouts. Discard completions for obsolete tokens. Deliver each completion to its polling surface and report a non-idle wait error on the call that observes it.
- Preserve selected-buffer identity. Use `StreamCompletion.More` for route liveness and `CQEResult.BufferMore` for the buffer. Give a successor suspension ownership of retained receive bytes and cap a delegated message slice at its length.
