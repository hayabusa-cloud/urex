# Nonblocking Outcomes

Sources: `code.hybscloud.com/iox` outcome semantics, `code.hybscloud.com/takt` loop semantics, and `urex` `Runtime.Send`.

```text
Ctrl[E] = {ok, wouldBlock, errMore} + fail(E)
Obs[P,E] = P x Ctrl[E]
Pi = explicit_outcome_merge_policy(Ctrl[E])

wouldBlock != fail
errMore != ok
```

On `wouldBlock`, identify who owns the next attempt and what can make it runnable. A `fail(error)` outcome permits release when the operation’s terminal policy discharges the resource.

`takt.Loop` retires the completed one-shot submission and resubmits the same suspension. Direct `Backend` callers own that retry. Use the token returned for each accepted submission. Its numeric value can repeat once the previous target and all admitted controls naming it have settled. The loop rejects completion-level `iox.ErrMore`. Use `StreamBackend` to receive successive observations of a multishot route.

`iox.ErrMore` means the operation remains active. At a multishot CQE, `MORE` keeps the native route live for another event. A generated workflow’s `Step` can instead return `ErrMore` after advancing its own frame, even on a local branch. Schedule that frame for the next owner round. Waiting for another CQE can leave it stalled. [Workflow service](../../spec/service.md#resuming-a-finite-workflow)

Both direct pollers deliver queued results before waiting on the ring. With a nonempty destination, an idle ring yields `(0, nil)`. On a shared ring, `(0, iox.ErrWouldBlock)` means the other poller must drain its full queue before this one can reap more completions. Service that poller on the same owner. Other wait errors also come back with zero results. The higher-level `Runtime.Poll` returns `iox.ErrWouldBlock` on an idle turn.

For `takt.StreamCompletion`, `More` is route-liveness evidence. `HasValue`, `Value:CQEResult`, and `EventErr` describe payload evidence at that frontier and are independent of `More`. `CQEResult.BufferMore` describes provided-buffer partial consumption, not route liveness. `EventErr` is not the outer `fail(error)` control case; stream-route terminality follows `More`.

The observation product also permits accepted progress with nonterminal control. `Runtime.Send` may return `iox.ErrWouldBlock` after copying and accepting the logical send. The runtime owns retry of that copy; callers slow upstream production but do not resubmit the same send.

The `sess` transport is a strict subset of this package-wide algebra: it admits `nil` and `iox.ErrWouldBlock`, while `iox.ErrMore` is out of contract.
