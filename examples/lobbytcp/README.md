# One lobby across two loops

Construct the bridge over a fresh lobby. Give each loop a `Server` with exclusive use of one `bridge.Origin`. The lobby owner calls `Step` until idle, waits on `Ready` and repeats. Drive each server's `Start` and `Poll` on its own goroutine. During idle periods retry within 200 µs. A local driver rechecks blocked output and remote returns even when no packet arrives.

In [bridge.New](../../lobby/bridge/owner.go), choose `slots` for concurrent sessions and `depth` for outstanding claims and commands per loop. A reply waiting for output still uses one credit. Retirement has its own reservation even when all credits are busy.

Both loops read the same [ticket order](../../lobby/bridge/order.go). A claim or command names its exchange. Retirement names the session slot directly, so the exchange can serve another session while retirement waits. The ring holds `depth + slots` tickets. Each takes one byte through 256 positions, two through 65,536 and at most five.

An origin uses the same [selection rule](../../lobby/internal/vacancy/tree.go) as room placement. One mask finds the lowest reusable slot and another finds the next slot to withdraw on stop. A slot awaiting retirement acknowledgment belongs to neither set. Each search visits at most six words. The owner checks for a duplicate player in at most 65 comparisons, using two links in each claim. Both bounds cover lookup alone.

[BenchmarkClaim](../../lobby/bridge/benchmark_test.go) measures a grant through retirement acknowledgment with one slot free out of 1 or 4,097. Setup and network I/O are excluded.

Each driver step offers at most one reply. A stalled reply moves to the back. The driver keeps running while a return is unread or a reply still needs a turn. Once every remaining reply has stalled, it waits for a write notification or the retry deadline. A write notification renews the pass even if it arrives partway through one.

The example assumes an authenticated, integrity-protected path. Supply the player from the connection binding and check a live grant on each request and output attempt. A raw TCP address alone cannot establish player identity.

The server sends a sequence-zero claim grant first. Then exchange one [match request](../match/README.md) and reply at a time. Each occupies one BinaryStream message. Identical pending commands coalesce. An invalid, conflicting or overloaded exchange closes its connection. The server retires the session on path loss. Replay is scoped to a live session.

Seal each loop before a planned stop. Keep polling while `Pending` and within the chosen grace interval. When `Pending` clears, an idle player can still hold a grant and a local copy can still be in flight. Keep the lobby owner running until every server completes `Shutdown`. Retry an incomplete drain on the same loop.

The driver calls `Origin.Stop` to withdraw the remaining sessions in slot order. A slot awaiting retirement acknowledgment needs no second withdrawal and remains unavailable for reuse. The origin publishes the retirement tickets together. The owner still processes each ticket separately.

[Two loopback clients](../testdata/roomview/native_test.go) exercise the shared owner. Spatial views stay local to that owner. [Send outcomes](server_test.go) exercise refusal, accepted submission pressure, revocation and reentrant close.

## Measure the bridge

From the repository root on a supported Linux host, run

```sh
GOWORK=off go test ./lobby/bridge -run '^Test(OriginSelection|ArrivalDuringClear|OriginTurnAllocations|TicketWidths|TicketOrders|RetirementOutlivesExchange|SparseStop|StopDuringRefusal|StopAllocations|IndependentLoops)$' -bench '^Benchmark(Origins|Ticket|Claim|Wake|Stop)$' -benchmem -cpu=1 -benchtime=200ms -count=10 -timeout=120s
```

[BenchmarkOrigins](../../lobby/bridge/arrival_test.go) compares the owner's arrival bits with a full scan at 2, 64 and 4,097 origins. Each turn answers a `Status`, delivers it and submits the next one. With one active origin, `sparse` also checks for idle before resubmitting. In `busy`, every origin has a request at the start of each turn. Compare at equal load and origin count. The benchmark runs on one goroutine and excludes contention between publishers.

[BenchmarkTicket](../../lobby/bridge/benchmark_test.go) reads a full ring of commands followed by retirements, with as many slots as credits. Compare indexing the exchange directly (`charge`) with following a slot’s pending credit (`slot`) at depths 128, 4,096 and 32,769. Each read checks the recovered slot and exchange. Publication, lobby decisions and network I/O are outside the timing.

[BenchmarkStop](../../lobby/bridge/benchmark_test.go) compares the batch with calling `Retire` for every slot. Each iteration includes claims, shutdown and acknowledgments for 1 or 4,097 players. Both cases use the same 4,097-slot index on one goroutine. Compare the two methods at equal occupancy. The timing excludes construction, cross-goroutine scheduling and network I/O.
