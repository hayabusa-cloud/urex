# Measuring performance

Run from the repository root on native Linux 6.18+ with `io_uring` enabled and the Go compiler with `atomix` intrinsics. For comparisons, keep the compiler, target CPU, kernel, power settings and `GOMAXPROCS` consistent. The public workflow runs on amd64 and arm64. [Installation](../README.md#installation) · [Benchmark workflow](../.github/workflows/benchmarks.yml)

## Locked memory

By default, a ring registers 512 buffers of 128 KiB each (64 MiB total). Linux can also count the submission and completion queues toward the locked-memory limit (`RLIMIT_MEMLOCK`). Include all rings running under the same account, even in separate processes.

As a starting point, allow 80 MiB (81920 KiB) for one default ring or 160 MiB (163840 KiB) for two. If startup fails with `fd: no memory`, check the soft and hard limits in each shell. In Bash, `ulimit -Sl` and `ulimit -Hl` display those limits in KiB.

## Choose a workload

| Question | Benchmark | What the comparison includes |
|---|---|---|
| What does the public framed send API cost for a fixed echo? | `BenchmarkNativeFramedRoundTrip32` | `Capability` and `Direct` express the same 32-byte framed plan over a Unix stream pair. Both include copies, guards, quota, socket I/O and receipt return. |
| What does separating read and write visits cost? | `BenchmarkNativePumpPressure` | Each iteration retries one prepared read and one queued write per resident with every context busy. `ReadFirst` and `SendFirst` compare one resident with and without a trailing read. `AlignedPair` and `OffsetPair` compare two residents with shared and separate visits. |
| How many attempts does a full queue cost? | `BenchmarkRuntimeRouteRetryPressure`, `BenchmarkRawSendRetryPressure`, `BenchmarkRawReceiveRetryPressure` | Each iteration runs one deferred pass against a refusing submission hook. The size is the number of entries per class. The route case combines connects, accepts and timers. Compare `attempts/op` as the backlog grows. |
| What does workflow control cost? | `BenchmarkWorkflowRoundTrip32` | `Lowered`, `Direct` and `Interpreted` run the same 32-byte TCP request/reply with an inbox and native output. |
| How does a byte stream or UDP exchange run? | `BenchmarkNativeByteStreamRoundTrip33`, `BenchmarkNativeDatagramRoundTrip32`, `BenchmarkNativePacketAttemptRoundTrip32` | Byte streams carry unframed bytes. The UDP attempt workload adds a producer wait and packet recovery to the loopback exchange. |
| Where does time go in policy or dispatch? | `BenchmarkPolicyLifecycle`, `BenchmarkPolicyCycle`, `BenchmarkHandlerTreeSearch` | Lifecycle compares direct and residual transitions. Cycle includes admission through retirement. Tree search times lookup with the tree and inherited guard already built. |
| How does a decoder handle batches and splits? | `BenchmarkMessageBoundaryPreparedInput`, `BenchmarkFramerMiddlewareBatch`, `BenchmarkFramerMiddlewareFragments` | Prepared buffers isolate steady-state parsing. Select a batch or fragment size with a subbenchmark. |

The workflow builds once per architecture and measures two suites in separate jobs. The `calibrated` job collects two batches of five samples per workload, targeting 200 ms per sample. The `tcp-read-pool` job runs both modes on the same runner, each for 10,000 waves.

Each job publishes its samples, summary and runner details as `urex-benchmarks-<arch>-<suite>-<attempt>`. The attempt number records when the suite ran, even if it reused binaries from an earlier attempt.

The Go test alarm stops before benchmarks begin, so the workflow uses an external 120-second timeout for each invocation, including setup and calibration.

To take two batches for selected workloads, compile once and run the binary twice.

```sh
(
  set -e
  go test -c -o urex.test .
  for _ in 1 2; do
    GOMAXPROCS=1 timeout --kill-after=5s 120s ./urex.test -test.timeout=120s -test.run '^$' \
      -test.bench '^(BenchmarkNativeFramedRoundTrip32|BenchmarkNativePumpPressure|BenchmarkWorkflowRoundTrip32)$' \
      -test.cpu=1 -test.benchmem -test.benchtime=200ms -test.count=5
  done
)
```

Round-trip timing starts after provisioning. A rounded `allocs/op` can hide a first-use allocation. `TestNativeFramedFreshIOAllocations` and `TestWorkflowFirstAndReusedIOAllocations` exercise first use separately. Keep observation capacity and timestamps consistent across cases. For a capacity test, retain messages or receipts up to the limit and measure refusal and return. [Observations](observations.md) · [Workflow benchmark](../workflow_benchmark_test.go)

`BenchmarkFramerMiddlewareBatchLatency` times one synchronous decoder callback, including clock reads. `TestRuntimeRunReadyLatency` measures write-to-callback delay and `TestRuntimeRunTimerLatency` reports timer lateness. Pair sparse-traffic latency with idle CPU. Timing the compiled test binary keeps compilation out of that sample.

```bash
GOMAXPROCS=1 go test -timeout 120s -run '^$' -bench '^BenchmarkFramerMiddlewareBatchLatency$' -benchtime=10000x .
GOMAXPROCS=1 go test -timeout 120s -run '^TestRuntimeRun(Ready|Timer)Latency$' -count=10 -v .
go test -c -o urex.test .
time GOMAXPROCS=1 ./urex.test -test.timeout=120s -test.run '^TestRuntimeRunIdleCancellation$' -test.count=10
```

## TCP read-pool benchmark

Compare `Pooled64`, which provides 64 pooled read buffers and falls back to owned buffers, with `Owned`, which allocates each connection's buffer. Both use 8 KiB reads, one server owner and the same loopback client. Start each sample in a fresh process.

```sh
go test -c -o urex.test .
for mode in Pooled64 Owned; do
  GOMAXPROCS=1 timeout --kill-after=5s 120s ./urex.test -test.timeout=120s -test.run '^$' \
    -test.bench "^BenchmarkTCPReadPool$/^$mode$" -test.cpu=1 -test.benchtime=10000x -test.benchmem
done
```

The client sends bursts and opens and replaces connections on a 10 ms schedule. Each wave contributes one latency sample when the server receives its first complete burst record. Scheduled latency starts at the planned send time and includes a late producer. Actual-send latency starts just before the write of that same record. The benchmark reports p99 with at least 100 samples and p99.9 with at least 10,000.

Read throughput includes burst records and connection greetings through drain. Check pool returns, actual offered load and late waves alongside latency. Compare server CPU and allocations per new connection separately from cold setup and idle CPU. [Server and buffer-return test](../runtime_read_pool_benchmark_test.go) · [Client schedule](../runtime_read_pool_load_test.go)

## Framed workflow under independent arrivals

Use `BenchmarkWorkflowOffered32` when new requests arrive independently of replies. Run the compiled binary with one fixed arrival window per benchmark iteration.

```sh
go test -c -o urex.test .
GOMAXPROCS=1 timeout --kill-after=5s 120s ./urex.test -test.run '^$' -test.bench '^BenchmarkWorkflowOffered32$' \
  -test.benchtime=1x -test.timeout=120s
```

A separate client offers 32-byte records to a 64-entry queue. Calibration selects the highest tested direct rate with no producer drops and at least 95% of scheduled replies observed at each quarter of the window. Direct and lowered workflows then receive identical schedules at 50%, 90% and 110% of that rate and at the larger of twice the reference rate or 64,000 requests/s.

Read scheduled-arrival latency together with producer rejects, sender lateness, replies observed at cutoff, drain time and server CPU per completion. Use cutoff backlog and rejected offers to tell whether the system kept up at each offered rate. [Offered-load benchmark and metrics](../workflow_load_test.go)
