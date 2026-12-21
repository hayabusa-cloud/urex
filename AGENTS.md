# urex

Use `urex` to run asynchronous file and socket I/O on Linux. It manages execution and resource lifetimes above `uring`. Your protocol defines the wire format, acknowledgments and recovery. [Installation](README.md#installation) covers Go 1.27+, Linux 6.18+ and the supported architectures.

## Start here

Choose [who drives the loop](README.md#choosing-an-io-api). Use `Runtime` for a connection service, `Backend` for individual requests, `StreamBackend` for repeated events or `LoopBackend` to run requests through `takt.Loop`. Follow the [caller guides](agents/INDEX.md) for the selected API.

## Critical invariants

- Give submission, polling and shutdown one owner. Keep callbacks nonblocking. Bound retained copies and pending work. Borrow callback data only for the call unless you explicitly retain a loan.
- [Identify who retries](agents/skills/retry-a-write.md). `Runtime.Send` accepts a copy on `iox.ErrWouldBlock` and rejects before copying on `ErrSendQueueFull`. A failed `ByteStream.Borrow` issues no draft.
- Only a successful `ByteStream.TrySend` or `Framed.TrySend` transfers a record. Keep polling and return the receipt once both `Done` and `Released` are true.
- Match tokens, generations and selected buffers. On a stream, `More` tells you whether the route continues. Inspect `HasValue` even on the final event and transfer or close every accepted socket.
- After cancellation, drain or timeout, service outstanding native work. Settle each descriptor's requests before closing or reusing it. [Ownership and release](agents/core.md)
- Compose middleware in order before serving. Recheck changing conditions when the action runs. Let the idle owner wait for readiness or use bounded backoff and reset it on progress.

## Compose a reply

The [guarded TCP server](examples/guarded-runtime/README.md#follow-one-reply) computes a reply once and checks permission before each attempt to send it. Choose the [roles](agents/compose.md) your protocol needs.

- [`tempo`](https://code.hybscloud.com/tempo) tracks whether the bytes and input EOF form a complete request.
- [`sess`](https://code.hybscloud.com/sess) describes the typed exchange between the local request handler and worker.
- [`kont`](https://code.hybscloud.com/kont) holds the pending write in a suspension that can resume at most once.
- [`cove`](https://code.hybscloud.com/cove) checks the current endpoint grant before each attempt.
- [`takt`](https://code.hybscloud.com/takt) dispatches the checked write and resumes the computation on acceptance.
- [`iox`](https://code.hybscloud.com/iox) distinguishes progress from a wait for capacity, independently of the byte count.

For complex tasks, use [Koto](https://code.hybscloud.com/Koto) to lift the specification, design and reduce the solution, prove its essential properties and compile the supported parts to Go with `code.hybscloud.com`.

## Check the handoff

From the module root, run `go test -v -count=1 -run '^TestGuardedPeer(Reply|Interrupted)$' ./examples/guarded-runtime`. A refused borrow preserves the pending write. Revoking permission before retry suppresses the reply. After acceptance, the owner returns the receipt even if the caller cancels.

## Task closure

Choose [checks](agents/verify.md) for the affected contract and distinguish proofs, tests, Linux execution and cost measurements. For package changes, follow the [contributor guide](agents/contribute.md). Semantic changes require the full [formal dependencies](agents/formal/INDEX.md#dependency-directed-reading) and correspondence with the source. [Package notes](agents/notes/INDEX.md)
