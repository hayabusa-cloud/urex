# Effect Runners

An operation signature states the request. A runner interprets it and tracks the external work it issues. The caller can still own the operands. For example, a cancellation reply can arrive before the original request completes. Keep the target’s backing valid until its terminal completion. [Runner realization](../formal/reify-runner.md) · [Target and control lifetimes](completion-routing.md#descriptor-and-token-reuse)

## Sources

- Ahman and Bauer, ["Runners in action"](https://arxiv.org/abs/1910.11629).
- [Backend](../surfaces/backend.md), [StreamBackend](../surfaces/stream.md), and [Runtime](../surfaces/runtime.md).
