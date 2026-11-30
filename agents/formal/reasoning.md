# Reasoning about a urex operation

## Judgment

Name the API and write its `J_urex` judgment. Identify the value assumptions (`Gamma`), operations (`Delta`), resources before and after (`Theta`), context (`chi`), session transition (`Sigma_0 => Sigma_1`), runner evidence (`Mu`), temporal obligations (`Phi`), and merge policy (`Pi`). Define the supported `Ctrl[E]` and derive `Obs[P,E] = P × Ctrl[E]` separately. [Judgment and notation](overview.md#judgment)

## From a claim to a check

| Task | Argument |
|------|----------|
| Design an operation | Type the term, reduce each admitted branch, and name the Go call that realizes each transition. |
| Review a contract | Derive the outcome and resource lifetime from the current API, then compare them with the specified term. |
| Diagnose a failure | Reduce the expected and observed executions to their first difference. Identify the violated premise or the Go operation that diverges. |

For example, a one-shot completion reporting `wouldBlock` ends that attempt. The owner may keep the logical operation and its operands for retry. An accepted control that still names the target keeps its numeric token reserved. Use the token returned by the next accepted submission to identify the new attempt. [Route reduction](reduction.md#route-reduction) · [Completion routing](../refs/completion-routing.md#descriptor-and-token-reuse)

State what the argument establishes and which assumptions remain open. Before changing behavior, update the model and identify the source check, test, or proof that distinguishes the corrected execution. [Verification](../verify.md)
