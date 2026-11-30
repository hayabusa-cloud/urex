# Verify formally

State the claim, its API or model term, and the assumptions that could change the result. List each obligation with the evidence that can establish it. [Verification by change](../verify.md#select-checks)

| Claim | What to check |
|-------|---------------|
| A model transition preserves an invariant | Follow the typing and reduction rules for every admitted outcome. Check ownership, contextual authority, and release. A recursive session also requires scope, guardedness, contractivity, and preservation under duality. [Formal dependencies](../formal/INDEX.md#dependency-directed-reading) |
| A finite model establishes safety or reachability | Give the initial state and bounds. For safety, check the invariant in every reachable state. For reachability, exhibit a trace to the named state. An exploration that hits its limit leaves the universal safety check incomplete. [Finite fixtures](../../spec/README.md#finite-models-and-expected-results) |
| An operation eventually retires | State which kernel, owner, and caller actions the claim requires. Check progress under those assumptions and inspect a counterexample where a required action stops, such as a caller keeping a loan. [Lifetime and service assumptions](../../spec/README.md#from-model-steps-to-owner-operations) |
| A theorem applies to Go | Name the theorem and its premises, the Go operation that supplies each premise, and the source checks that establish that correspondence. [Proofs](../../proofs/README.md) · [Source checks](../notes/verification-boundary.md#current-source-correspondence) |
| Native behavior agrees with the model | Run a test that distinguishes the claimed behavior from an incorrect implementation. Examples include both target/cancel completion orders, queued output before a wait error, and holding backing across a shutdown timeout. [Runtime safety cases](review-runtime-safety.md) · [CI test selection](../../.github/workflows/ci.yml) |

State exactly what each check establishes. Identify an unverified premise or an untested target wherever the claim depends on it.
