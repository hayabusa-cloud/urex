# urex

`urex` manages asynchronous file and socket I/O and resource lifetimes above `uring`. Your protocol defines the wire format, acknowledgments and recovery. [Requirements](README.md#installation) include Go 1.27+ and Linux 6.18+.

## Start here

Choose [who polls](README.md#choosing-an-io-api), then follow the [caller guide](agents/INDEX.md) for your task.

- [Runtime](agents/recipes/service.md) owns connections and dispatches callbacks.
- [Backend](agents/recipes/request.md) returns a token for each one-shot request you submit.
- [LoopBackend](agents/surfaces/loop-backend.md) lets `takt.Loop` handle one-shot replies.
- [StreamBackend](agents/recipes/stream.md) delivers repeated accept or receive events until `More` is false.

## Critical invariants

- Give submission, polling and shutdown one owner. On a shared ring, [drive both pollers](agents/refs/completion-routing.md#sharing-one-ring). Match the whole one-shot batch before callbacks can submit.
- Keep callbacks nonblocking. Copy or explicitly retain input you need after return. Bound pending work and retained bytes. Wait for readiness or back off when idle. Reset on progress.
- [Check who retries](agents/skills/retry-a-write.md). `Runtime.Send` accepts a copy on `iox.ErrWouldBlock` and copies nothing on `ErrSendQueueFull`. A refused `Borrow` issues no draft.
- Only a successful `ByteStream.TrySend` or `Framed.TrySend` transfers the record. Return the receipt after both `Done` and `Released`, even on failure.
- Match stream generations and account for selected buffers. Inspect `HasValue` even on the final event. Adopt or close each [acquired fd](agents/refs/resource-ownership.md#acquired-results), including fd zero.
- After cancellation, timeout or loop exit, [drain outstanding requests](agents/recipes/shutdown.md). Keep fds open and operands live through target completion.

## Compose a reply

Compose middleware in order before serving. Use the [roles](agents/compose.md) your next action depends on.

- [`iox`](https://code.hybscloud.com/iox) separates byte counts from the decision to proceed, wait or stop.
- [`kont`](https://code.hybscloud.com/kont) keeps a pending operation in a suspension you can resume at most once.
- [`tempo`](https://code.hybscloud.com/tempo) tracks what remains due when the next action depends on past events.
- [`cove`](https://code.hybscloud.com/cove) checks changing requirements when the protected action runs.
- [`takt`](https://code.hybscloud.com/takt) matches completions to waiting computations and drives resumption.
- [`sess`](https://code.hybscloud.com/sess) describes which typed exchanges each endpoint can perform next.

For complex tasks, use [Koto](https://code.hybscloud.com/Koto) to lift the specification, design and reduce the solution, prove its essential properties and compile the supported parts to Go with `code.hybscloud.com`.

## Check the handoff

Run the [guarded TCP reply](examples/guarded-runtime/README.md#follow-one-reply) tests from the module root.

```sh
go test -v -count=1 -timeout 120s -run '^TestGuardedPeer(Reply|Interrupted)$' ./examples/guarded-runtime
```

A refused borrow keeps the write pending. Revoking permission before retry suppresses the reply. After acceptance, the owner returns the receipt even if the caller cancels.

Choose [checks](agents/verify.md) for the affected [contract](agents/core.md). Distinguish proofs, tests, Linux execution and cost measurements.

## Package changes

Follow the [contributor guide](agents/contribute.md) and [package notes](agents/notes/INDEX.md). For semantic changes, trace the full [formal dependencies](agents/formal/INDEX.md#dependency-directed-reading) and verify correspondence with the source.
