# Specialist workflows

For a request, stream, or service, start with its [recipe](../recipes/INDEX.md). Use a workflow below when the task needs a design decision, implementation, or proof.

| Task | Result |
|------|--------|
| [Retry a write](retry-a-write.md) | Decide who retries under pressure and who returns the receipt after acceptance. |
| [Analyze requirements](analyze-requirements.md) | Map each requirement to an API, an owner, and a check. |
| [Lift a formal system](lift-formal-system.md) | Express a Go operation as a judgment with explicit resource transitions. |
| [Reason formally](reason-formally.md) | Reduce a claim under its assumptions or identify the branch that violates it. |
| [Verify formally](verify-formally.md) | Match each claim to a proof, source check, or test and its scope. |
| [Compile to Go](compile-to-go.md) | Implement the judgment on the smallest API that admits it. |
| [Generate a client formal system](generate-client-formal-system.md) | Derive the peer protocol and check duality. |
| [Compile client code](compile-client-code.md) | Implement that protocol on the client's runtime. |
| [Review runtime safety](review-runtime-safety.md) | Trace each accepted resource through cancellation and release. |
| [Design middleware](design-middleware.md) | Specify event order, delegation, binding, and cleanup. |
| [Write examples](write-examples.md) | Demonstrate one public contract with a buildable or executable example. |
