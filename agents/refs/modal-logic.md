# Modal Logic

Evaluate a requirement at a world. Necessity (`Box`) asks whether it holds in every accessible world. Possibility (`Diamond`) asks whether it holds in at least one.

In `urex`, `ConnReqExpr` describes a connection requirement. `RuntimeWorld` supplies observations, and a step index bounds the claim being checked. A stored context can describe an earlier turn. Evaluate a changing guard at the action it protects. [Context and runner evidence](../formal/coeffects-runtime.md) · [Runtime world](../../runtime_world.go)

## Sources

- Stanford Encyclopedia of Philosophy, ["Modal Logic"](https://plato.stanford.edu/archives/spr2023/entries/logic-modal/).
- Stanford Encyclopedia of Philosophy, ["Modern Origins of Modal Logic"](https://plato.stanford.edu/entries/logic-modal-origins/).
- ["Contextual Modal Types for Algebraic Effects and Handlers"](https://arxiv.org/abs/2103.02976).
- ["Modal Effect Types"](https://arxiv.org/abs/2407.11816).
