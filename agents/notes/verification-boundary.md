# Verification scope

## Current source correspondence

The framed-input verifier checks that `Decode` and `Finish` use the same decoder across receives. With a serialized owner and all supplied bytes consumed, EOF in a partial header or payload yields `io.ErrUnexpectedEOF`. [Go source checks](../../spec/README.md#what-the-go-source-checks-establish) · [EOF theorem](../../tools/verify/decoder_end.lean.in)

In the finite lifetime model, a receive on a silent connection can stay pending even if the owner polls fairly. Retiring it requires cancellation and kernel service. The Lean theorem `Urex.Progress.components` proves that a finite set of obligations clears if each count never increases after stop and every positive count eventually drops. For a caller-held loan, this requires the caller to return it. [Lifetime model](../../spec/README.md) · [Retirement theorem](../../proofs/Urex.lean#L192)

## Outcome and route control

A terminal receive can carry both a selected buffer and an error. The decoder tests check the buffer ID and `EventErr` even when `More` is false. `BufferMore` tells the caller whether the kernel can still use that buffer. [Stream decoder tests](../../stream_backend_internal_test.go) · [Completion values](../refs/completion-routing.md#completion-values)

## Poll control

The shared-ring tests preload each poller’s queue and check that it delivers its own output before waiting. The control tests complete a target before, between or after two controls and check when its token becomes available for reuse. [Queue-first polling](../../completion_queue_internal_test.go) · [Target and control retirement](../../backend_control_internal_test.go)

## Native regression tests

| Question | Check |
|----------|-------|
| Can an accept still deliver a descriptor during cancellation? | A TCP peer connects before cancellation. The test collects the accepted descriptor, closes it and observes both the terminal stream event and the separate cancel reply. [Live accept and cancellation](../../direct_drain_test.go) |
| What can a canceled UDP attempt report? | The test observes the logical cancellation, waits for the kernel result, returns the attempt and sends another packet on the same socket. [Packet attempt tests](../../datagram_attempt_test.go) |
| What does an allocation check cover? | Framed, byte-stream and datagram tests measure first use after provisioning and subsequent reuse. The performance guide describes the workloads and how to measure them. [Stream tests](../../native_benchmark_test.go) · [Datagram tests](../../datagram_benchmark_test.go) · [Measurement guide](../../docs/performance.md) |

The CI workflow identifies the Linux targets that execute these cases and those checked by cross-compilation. [CI workflow](../../.github/workflows/ci.yml)
