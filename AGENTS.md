# urex Agent Guidelines

**Local intent → composable contracts → direct execution.** `urex` owns execution and resource lifetimes above `uring`; protocol packages own wire semantics, peer behavior and recovery.

Target Go 1.27+ and Linux 6.18+ on amd64, arm64, riscv64 or loong64.

## Start Here

Use the [I/O API guide](README.md#choosing-an-io-api) to choose a surface. The [task router](agents/INDEX.md) links its [core contracts](agents/core.md), recipes and [verification](agents/verify.md). Package changes also follow [contribute](agents/contribute.md).

## Critical Invariants

- Serialize submission, polling and lifecycle on the selected owner. Handlers do not block.
- Determine retry from admission. When `Runtime.Send` returns `iox.ErrWouldBlock` under SQ pressure, Runtime owns the accepted copy and retries submission. `ErrSendQueueFull` rejects before copying. `Framed.TrySend` transfers its record only on success.
- Preserve token, generation and selected-buffer evidence. `StreamCompletion.More` governs the route. Each successful accept on that route creates a separate fd to transfer or close, including the final one.
- After cancellation, logical drain or timeout, keep servicing outstanding native work. Settle each fd's targets before close or reuse. Borrow callback data only for the call and bound retained copies and pending work.
- Preserve middleware order and dynamic checks; resolve fixed composition before execution where justified. Add [computation, context and protocols](agents/compose.md) as needed.
- Treat CPU efficiency and low latency as joint requirements: bounded pause, readiness/backoff, reset on progress.

## Task Closure

Define acceptance from the affected contract. Semantic changes require its full [formal dependency closure](agents/formal/INDEX.md#dependency-directed-reading) and source correspondence. Distinguish obligations, proofs, tests, real-Linux execution and cost measurements.

For ownership decisions and the code and tests behind them, see the [package notes](agents/notes/INDEX.md).
