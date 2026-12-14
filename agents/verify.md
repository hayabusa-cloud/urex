# Verification

Start with the caller-visible observation that would change if the implementation were wrong. For a semantic change, follow the affected [formal dependencies](formal/INDEX.md#dependency-directed-reading). Reduce fixed composition, check the obligations, compile, and compare the emitted behavior with the model.

## Select Checks

| Change | Check |
|--------|-------|
| Documentation or navigation | Follow the task from the index. Resolve relative links and fragments, preserve definitions and examples, and check API descriptions against Go source. |
| Go example or API mapping | Compile the affected packages against the declared modules and any active workspace. Run the example or test that demonstrates the claimed behavior. |
| Ownership or runtime dispatch | Exercise refusal, accepted work, cancellation in both completion orders, and exact release on a supported Linux target. Include the race suite. [Runtime safety review](skills/review-runtime-safety.md) |
| Model, assembly, or generated workflow | State the model bounds and fairness assumptions. Run the [finite contract checks](../spec/README.md) and [Lean proof checks](../proofs/README.md) that cover the change. Check emitted Go with the [workflow recognizer](../spec/workflow.md) and trace [owner service](../spec/service.md). |
| Waiting, scheduling, or performance | Compare the same operations and cleanup under the same load. Measure CPU and latency together. [Performance guide](../docs/performance.md) |

## Contract Evidence

Choose cases that distinguish the behaviors in question.

- **Admission.** Distinguish full application storage from a full submission queue. Check whether the caller or the runtime owns the next attempt and what can unblock it. [Acceptance rules](core.md#admission-and-outcomes)
- **Stream writes.** Hold ordinary contexts with quiet reads. Check that the first eligible queued SEND can post, a full submission queue preserves its offset and the writer context returns only after both target and cancel have settled. With three continuously ready writers, alternate a single grant with no capacity. Check header and payload order, slot reuse and the shutdown cut from a rotated start. [Service tests](../service_internal_test.go) · [Shutdown](../native_input_test.go)
- **Stream reads.** Give three ready readers one ordinary context, alternating with sweeps that have none. Check that each gets a turn before any reader rearms. A missing input buffer must leave the turn to a prepared reader. With the outer two writers backlogged and two posts available, check that the middle reader goes next. At the front, distinguish a reserved write with a waiting successor from a sweep with no posts, including local completion of an empty record. [Service tests](../service_internal_test.go)
- **UDP.** Hold all ordinary request contexts and send a packet to one host while a neighboring socket stays quiet. Check delivery and rearming before returning any context. For a broadcast or multicast request on a wildcard socket, check the reply's source at the peer. [UDP receives and replies](recipes/protocol.md#udp-receives-and-replies)
- **Completion.** Reap a final event with a value or selected buffer. Check `More`, `EventErr`, and `BufferMore` independently. On a shared ring, deliver queued output before waiting and report a non-idle wait error with zero output. [Completion routing](refs/completion-routing.md)
- **Lifetime.** Trace target and cancel replies, fd reuse, and backing held across a drain timeout. Include an accept that succeeds during cancellation. A stopped consumer can still own a message or a loan. [Ownership](refs/resource-ownership.md) · [Shutdown](recipes/shutdown.md)
- **Composition.** Exercise callback reentry, graph binding, finalization after suppressed notifications, and a successor that retains input. Check `next` on zero-, one-, and multi-call branches when claiming shallow-handler correspondence. For sessions, check duality and guarded recursion. [Middleware](formal/middleware.md) · [Client duality](guide/client-duality.md)

## Commands

Run package checks from the module root on a [supported target](../README.md#installation).

| Command | What it establishes |
|---------|---------------------|
| `GOWORK=off go test -mod=readonly -c -o /dev/null ./...` | Packages and tests compile against the declared module graph. |
| `go test -c -o /dev/null ./...` | Packages and tests compile with the active workspace, when present. |
| `GOWORK=off go vet ./...` | Static diagnostics for the declared graph. |
| `GOWORK=off go test -timeout 120s ./...` | Executes the selected package tests. Native claims require their relevant `io_uring` paths to run. |
| `GOWORK=off go test -race -timeout 120s ./...` | Checks for races on executed paths. |

`go test -c` compiles without executing tests. A `-run` filter still permits package initialization and `TestMain`. [Go test command](https://pkg.go.dev/cmd/go#hdr-Test_packages)

The [CI workflow](../.github/workflows/ci.yml) defines native runs, cross-builds, coverage, and proof checks. When changing test selection, verify that each required regression runs and that a skipped native case fails the job. For a claim about a whole target, run the full suite there with the declared dependencies. A published result covers the target and cases exercised.

Keep the raw verifier output directory private. A shared report can state which checks completed, their bounds and their outcomes. [Verifier output](../spec/README.md#run-the-verifier)

## Runtime Cost

Measure construction, first use on provisioned state, and reuse separately. Include fragmentation, backpressure, cancellation, and shutdown when they are part of the path. Match checks, copies, queue bounds, and middleware order in the direct baseline. Inspect generated code, escapes, allocations, retained memory, indirect calls, and synchronization. `Runtime.Send` copies accepted data and `LoopBackend` can box a completion. [Allocation checks](notes/verification-boundary.md#native-regression-tests)

For a latency result give the offered load, polling budget, backoff/reset policy, clock origin and resolution, queueing scope, and tail percentiles. A bound on requested sleep does not bound scheduler delay. The workflow theorem counts abstract primitives. Machine costs require measurements of the compiled path. [Benchmark workflow](../.github/workflows/benchmarks.yml)
