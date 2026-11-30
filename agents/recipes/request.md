# One-Shot Request

Use the [Backend card](../surfaces/backend.md). Add [LoopBackend](../surfaces/loop-backend.md) only for general continuation interpretation.

1. Name the operation, caller-owned fd and operand storage. Keep all buffer/iovec/registered-table backing valid through the target completion. Choose a bounded in-flight request budget and reusable completion slab.
2. Submit once. On failure there is no accepted token; handle pressure or failure before retry. On success record the returned token and its resources.
3. Poll on the owner. Match every returned token to its request before invoking a callback that can submit work. Interpret each result by operation and check `Completion.Err`. A successful `AcceptOp` or `OpenAtOp` transfers an fd, including zero. Assign it an owner or close it. For completion-level would-block, account for progress and record the token of any accepted retry. An idle `(0, nil)` needs an external wait or backoff policy.
4. If canceling, target the original token. Keep cancel and target requests distinct and continue driving completion, including successful acquisitions that win the cancellation race. A returned result does not release unrelated or still-live backing.
5. Retire request resources only with the required terminal evidence. Follow [shutdown](shutdown.md) before fd/ring retirement, including failures in the interpreter or application.

Check SQ exhaustion, partial progress, kernel error with its raw result, cancellation races, stale tokens and no leaked resources. If sharing a ring with streams, check both bounded queues drain. Measure first-use and warmed costs separately under [verification](../verify.md).

For elapsed time use `TimeoutOp`. For a read deadline use the raw linked-pair recipe. Separate `Backend.Submit` calls cannot form the pair. [Timer and pair tests](../../deadline_test.go) · [Raw pair](https://github.com/hayabusa-cloud/uring/blob/v0.1.1/README.md#deadline-composition)

Use the public [Backend tests](../../backend_test.go) for executable API usage and the [operation inventory](../refs/operation-surface.md) for operand-specific contracts. A compile check alone does not execute those cases.

The [temporal completion example](../../examples/temporal-completion/main.go) composes a timeout and its cancellation with `tempo`. It keeps both completion obligations visible and drains them before stopping the ring. Run `go run ./examples/temporal-completion` on Linux; `tempo` describes the state while the caller performs submission, polling and teardown.
