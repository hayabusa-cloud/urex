# One lobby across two loops

Two TCP servers can place players in the same room even when they run on separate event loops. Each server sends requests through its own `bridge.Origin`. One lobby owner makes the placement decisions and sends them back to the originating loops. [Follow two clients](../testdata/roomview/README.md)

## Set up the loops

Create a bridge over a fresh lobby with your [room selection policy](../match/README.md#choosing-a-room). Give each loop a `Server` with exclusive use of its origin. The lobby owner calls `Step` until idle, waits on `Ready` and repeats. Call each server’s `Start` and `Poll` on its own goroutine. During idle periods, poll again within 200 µs so the local driver can check blocked output and replies from the lobby even when no new data arrives.

In [bridge.New](../../lobby/bridge/owner.go), choose `slots` for concurrent sessions and `depth` for outstanding claims and commands per loop. A reply waiting for output still uses one credit. Retirement has its own reservation even when all credits are busy.

### Ticket order and slot reuse

Both loops read the same [ticket order](../../lobby/bridge/order.go). A claim or command names its exchange. Retirement names the session slot directly, so the exchange can serve another session while retirement waits. The ring holds `depth + slots` tickets. Each takes one byte through 256 positions, two through 65,536 and at most five.

An origin uses the same [selection rule](../../lobby/internal/vacancy/tree.go) as room placement. One mask finds the lowest reusable slot and another finds the next slot to withdraw on stop. A slot awaiting retirement acknowledgment belongs to neither set. Each search visits at most six words. The owner checks for a duplicate player in at most 65 comparisons, using two links in each claim. Both bounds cover lookup alone.

[BenchmarkClaim](../../lobby/bridge/benchmark_test.go) measures a grant through retirement acknowledgment with one slot free out of 1 or 4,097. Setup and network I/O are excluded.

## Deliver a reply

Each driver step calls `Origin.StepReady` to read at most one return and offer at most one reply. If a connection's send queue is full, its reply waits. A write notification calls `Origin.Wake` for that session alone. The reply joins behind those already due a turn. Repeated notifications preserve its place.

If a notification never comes, a 200 µs timer gives all waiting replies another turn. Traffic on another connection cannot postpone an armed deadline. If every queue stays full and no new work arrives, the next interval starts after the last refusal. Even a slow offer leaves the full interval for the queue to drain. [BenchmarkWake](../../lobby/bridge/wake_test.go) compares waking one session with rechecking every reply.

## Authorize requests and retries

The example assumes an authenticated, integrity-protected path. Supply the player from the connection binding and check a live grant on each request and output attempt. A raw TCP address alone cannot establish player identity.

Each origin owns a consecutive range of session slots. The server keeps one delivery record per slot. Input finds the record by connection. A reply finds it by slot and must match the full session, including its generation. A callback can close a connection, so the server checks the session again after `Permit` and `Send` before acting on their results. [Return path tests](binding_test.go)

The server sends a sequence-zero claim grant first. Then exchange one [match request](../match/README.md) and reply at a time. Each occupies one BinaryStream message. Malformed requests and unknown names close the connection without calling `Permit`. Every valid copy gets a fresh check. If the callback seals input or replaces the session, the old request stops there. [Input tests](server_test.go)

An identical pending command coalesces even when the client switches between code and path. It leaves the retry timer and pending wakes unchanged. The server closes the connection on denial, conflicting pending commands or overload. Losing the connection retires the session and ends replay.

A player can retry a seat request, receive the original grant and immediately leave. The [retry and leave](retry_test.go) can arrive together. The server remembers the sequence of the last transferred decision for each session. It can hold the leave until the owner confirms an exact replay. The server then rechecks permission, discards the unsent duplicate and uses the freed credit for the leave. A copy already accepted by the runtime can still arrive. Feed each reply to `match.Pending.Step` to ignore stale copies.

Each waiting command belongs to a different outstanding retry. The server therefore needs only `Origin.Depth()` waiting slots even when it serves many more players. Disconnecting a player frees the waiting slot immediately. The session itself stays reserved until the owner acknowledges retirement.

Each [waiting slot](successor.go) uses 40 bytes. The last transferred decision fixes the next sequence number. A leave still needs the entire seat supplied by the client, even if the owner will refuse it. Since that seat must have a nonzero session generation, zero can identify the shorter commands. A separate operation code in those commands distinguishes `Fill` for pool zero from `Status`.

## Shut down both loops

Call `Seal` to close input on each loop. A successor already waiting behind a retry can still enter the bridge. Poll while `Pending` and within the grace interval. When `Pending` clears, an idle player can still hold a grant and a local copy can still be in flight.

`Shutdown` ends the grace interval. Even inside an access callback it immediately prevents waiting commands from entering the bridge. Keep the lobby owner running until every server completes shutdown. Retry an incomplete drain on the same loop.

The driver calls `Origin.Stop` to withdraw the remaining sessions in slot order. A slot awaiting retirement acknowledgment needs no second withdrawal and remains unavailable for reuse. The origin publishes the retirement tickets together. The owner still processes each ticket separately.

[Two loopback clients](../testdata/roomview/native_test.go) exercise the shared owner. Spatial views stay local to that owner. [Send outcomes](server_test.go) exercise refusal, accepted submission pressure, revocation and reentrant close.

## Measure the bridge

From the repository root on a supported Linux host, run

```sh
GOWORK=off go test ./lobby/bridge -run '^Test(OriginSelection|ArrivalDuringClear|OriginTurnAllocations|TicketWidths|TicketOrders|RetirementOutlivesExchange|SparseStop|StopDuringRefusal|StopAllocations|IndependentLoops)$' -bench '^Benchmark(Origins|Ticket|Claim|Wake|Stop)$' -benchmem -cpu=1 -benchtime=200ms -count=10 -timeout=120s
GOWORK=off go test ./examples/lobbytcp -run '^Test(ReturnPath|RefusedReturnPath|ReplaceDuringInputGrant|ReplaceDuringOffer|ReplyCrossingAllocations)$' -bench '^BenchmarkReturnPath$' -benchmem -cpu=1 -benchtime=200ms -count=10 -timeout=120s
```

[BenchmarkOrigins](../../lobby/bridge/arrival_test.go) compares the owner's arrival bits with a full scan at 2, 64 and 4,097 origins. Each turn answers a `Status`, delivers it and submits the next one. With one active origin, `sparse` also checks for idle before resubmitting. In `busy`, every origin has a request at the start of each turn. Compare at equal load and origin count. The benchmark runs on one goroutine and excludes contention between publishers.

[BenchmarkTicket](../../lobby/bridge/benchmark_test.go) reads a full ring of commands followed by retirements, with as many slots as credits. Compare indexing the exchange directly (`charge`) with following a slot’s pending credit (`slot`) at depths 128, 4,096 and 32,769. Each read checks the recovered slot and exchange. Publication, lobby decisions and network I/O are outside the timing.

[BenchmarkStop](../../lobby/bridge/benchmark_test.go) compares the batch with calling `Retire` for every slot. Each iteration includes claims, shutdown and acknowledgments for 1 or 4,097 players. Both cases use the same 4,097-slot index on one goroutine. Compare the two methods at equal occupancy. The timing excludes construction, cross-goroutine scheduling and network I/O.

[BenchmarkReturnPath](binding_test.go) compares slot lookup with a map keyed by the full session. Both use the same records and visit every slot in order. Compare live and stale generations separately at 1 and 4,097 slots. Each iteration includes one lookup and a result check. Setup, permission checks and sending are outside the timing.
