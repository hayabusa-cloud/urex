# Style

Write for the caller deciding what to do next. Use the exported Go name for an API and the model's notation for a law.

## Naming

| Term | Use it for |
|------|------------|
| `errMore` / `iox.ErrMore` | The formal control outcome / its Go value. |
| `IORING_CQE_F_MORE` / `StreamCompletion.More` | Kernel evidence that more completions follow / whether the stream route remains live. |
| `EventErr` / `BufferMore` | An error on this event / continued kernel use of this selected buffer. |
| `wouldBlock` | Pending or retryable logical work. Name the owner of the retry and what happened to the previous token. |
| Target completion / cancel completion | The result of the original request / the result of the request to cancel it. |

## Shape

State who calls the operation, what success or refusal transfers, and which observation permits reuse. Distinguish a callback borrow, an accepted copy, and a caller-owned handle. Keep formal notation where it defines a rule. [Core contracts](../core.md)

## Evidence Wording

Use “must” for an obligation. For an implementation claim, link the operation or test. For a theorem, name its premises. For a runtime claim, identify the cases and target covered by a published run. [Verification scope](../notes/verification-boundary.md)
