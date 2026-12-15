# Owner service and progress

A receive can stay pending on a silent socket across any number of polls. If closing the endpoint depends on cancelling that receive, the owner needs space to submit the cancel and completions for both requests. Caller-held input must also be returned before retirement. [Lifetime model and assumptions](README.md#bounds-and-progress-assumptions)

## One poll turn

With `Policy` enabled, an uninterrupted `Runtime.Poll` advances closing connections and timers, reaps a batch of completions, refreshes raw-idle observations for positive stream I/O, and expires due policy deadlines. It then dispatches the batch, retries pending work, pumps native streams and datagrams, steps eligible drivers, and finishes deferred policy retirement. Without `Policy`, pending retries precede the reap. Stop or error can cut the round short. A guard can still expire an endpoint at submission or delivery. [Runtime loop](../runtime.go) · [Policy deadlines](../policy_deadline.go)

Even on a turn with no completion, advancing a closing connection or timer, admitting or retiring deferred pending work, expiring a policy deadline, advancing native stream or datagram work, stepping an eligible driver, or accepting a callback stop request whose initial drain round has no error counts as progress. A refused retry stays pending. After accept or connect, the runtime attempts the first receive. While native input is open, the pump retries the same writable suffix and block generation after refusal or a retryable completion with no bytes. An accepted receive keeps that suffix until its target completes. Ending input in the opening callback leaves output usable. [Native stream pump](../native_runtime.go)

### Deferred submissions

One pass retries raw sends, connects, raw reads, accepts and timer reads in that order. Only queued sends can use a private context here. An admission refusal for lack of a context or submission slot ends this pass. It preserves earlier progress and leaves the refused request and unvisited work pending. The next pass checks eligibility and available capacity again. A completion reporting `EAGAIN` describes an earlier post and carries no information about current submission capacity.

With fixed capacity, every remaining valid post in this order would also fail. If the kernel frees a slot during the pass, the owner can use it on a later attempt. Other parts of `Poll` still run, including the native pump where a queued write may have its own context. The order within each pending map is unspecified. [Refusal criterion](../proofs/Urex/CancelCapacity.lean) · [Mixed backlog](../runtime_internal_test.go)

### Waiting raw sends

Suppose one ordinary request context is available to two raw writers. If every short write immediately reuses the returned context, the other writer can wait through arbitrarily many successful submissions. Give the next attempt to the oldest waiting connection. A refusal for lack of a request context or SQ slot leaves it first and ends the send pass. A posted SEND consumes a turn even if its completion later reports `EAGAIN`. A new send, a short-write suffix and a queued successor all respect earlier waiters. Other records on the same connection need no separate place.

With `k` predecessors, a continuously eligible waiting segment gets its turn by the next `k + 1` successful raw SEND submissions. Each earlier submission removes one predecessor. A withdrawal can only shorten the wait. Counting polls would require an additional premise that the owner actually obtains submission capacity for these writes. A grant covers one submission, and the peer and kernel still determine byte progress.

A raw runtime reserves one request context for queued SENDs. Direct `Send` attempts use ordinary contexts. If the first attempt reports `ErrWouldBlock`, the owner already holds the bytes. On retry the head uses its private context first, falling back to the pool if the private context is busy. A refusal for lack of SQ space leaves the head in place and consumes no context.

Even if every ordinary context belongs to a silent read, one queued SEND can now post. If that write needs cancelling, the owner can still use the separate cancellation context. Whichever completion arrives first, the writer identity stays busy until both have settled. Further progress requires continued polling, SQ service and eventual settlement of earlier holders. A peer that stalls a posted write can still delay other writers when the pool is full. [Exact capacity](../proofs/README.md#servicing-cancellation)

The owner unlinks a connection before descriptor reuse. On a terminal submission error it removes the head before invoking callbacks and ends the pass. A callback can close another waiter or introduce fresh work. Each pass therefore tries only the successful prefix of the original queue and at most one more head. [Runtime](../runtime.go) · [Retry links](../sendq.go) · [Service proofs](../proofs/Urex/SendQueue.lean)

For example, let A and B wait ahead of X. After one post, close B and allow one more post. In order A, B, X the second post goes to X. In order B, A, X the second post goes to A. X can distinguish the orders from its own service alone. [What one waiter can observe](../proofs/README.md#raw-send-storage)

### Raw receive admission

A peer sends a request and waits for its reply. The writer reserve is busy, the request's read holds the last ordinary context and a raw SEND is waiting. Immediately rearming the read on completion can delay the reply until the unrelated holder releases the reserve.

The owner serves waiting raw SENDs before posting raw reads. Once every waiting writer has posted, reads can use spare capacity immediately, even while those SENDs are in flight. First reads and rearms share a second FIFO. A connection can wait once in each direction. Each pass stops at the first refusal or terminal error. Closing a connection withdraws both entries before reuse.

Let `w` writers wait, `f` ordinary contexts be free and `s` be one if the writer reserve is idle, zero otherwise. The waiting writers need `max(0, w − s)` ordinary contexts. Up to `max(0, f − max(0, w − s))` reads can post without reducing the number of writers that can run together. Serving writers first also protects their place in the shared SQ.

For an isolated batch of `B` remaining bytes, let `c` initially count free ordinary contexts, the idle writer credit and posted SENDs. At every subsequent submission boundary at least `min(c, w + p)` writers can hold contexts together. When `c > 0` and work remains, some SEND is outstanding or has room to post. With `p₀` initial posts and `a` target `EAGAIN` returns, at most `2(B + a) − p₀` further SEND posts and target returns are needed. A positive completion of `k` bytes saves `2(k − 1)` events versus one-byte completions.

Drain assumes continued owner and submission service, eventual target completions, finitely many retries and no new writes, terminal errors, closes, expiry or competing claims on this supply. Already posted reads can stay silent. A continuous backlog of new writes can delay reads indefinitely. [Core proofs](../proofs/README.md#raw-send-storage)

### Work per turn

For the fixed native stream profile, let `N` be the resident capacity, `R` the number of physical completion-route slots and `C` the maximum batch of completion queue entries (CQEs). Each resident has a decode quantum `Q`, input block count `I`, message capacity `M` and output record count `O`. The estimates count visits, probes and primitive attempts on the serialized owner.

| Work | Bound and condition |
| --- | --- |
| Closing connections | The initial close sweep visits at most `N × R` route slots. The close check at the end of target dispatch can add up to `C × R` slot visits per batch. Each new cancel also requires submission and route-table updates. |
| CQE observation and dispatch | Each pass visits at most `C` entries. Dispatch recycles eligible terminal contexts before callbacks. A pending cancel retains its target context. The handoff checks the recorded peer token and target identity. |
| Deadline expiry | At most `MaxExpired` due entries per pass. The heap holds at most `3N` entries. Removing an entry takes logarithmic heap depth, and stopping an endpoint disarms at most three deadlines. |
| Pending work and native pump | Deferred retries make at most one refused submission per pass. Successful posts, stale entries and terminal failures can still require a full traversal. The pump makes `N` visits with aligned orders, plus a trailing read if a send leads. With a nonzero read offset it makes `2N` visits. An eligible framed resident gets at most `Q` decoder calls and one attempt each to receive, send the head record and finish output. Receive rotation can search `I` blocks. |
| Stop and retirement | Discard walks up to `M` message slots and `O` output records per resident. Callers keep their taken messages and accepted receipts. At dispatch exit the policy can visit up to `N` queued residents and finalize those with zero claims. |

A buffered neighbor can use its full decode quantum, and a refused receive can remain pending, while later residents still get a visit. Admission to a contended submission queue (SQ) requires a slot to become available to that request. Count table probes, nested close scans, guard-triggered aborts, timers and application callbacks wherever they run. The visit bounds follow the Go loops. The lifetime model takes owner service as a premise. [Service regression](../service_internal_test.go) · [Route lookup and deletion](../proofs/README.md#completion-routes-at-close)

### Native send admission

The `Framed` and `ByteStream` pump alternates reads and writes over `L = 2N` positions. It stores a start `b` and a read offset `h`, both initially zero. Position `2i` reads from slot `(i − h) mod N`. Position `2i + 1` writes from slot `i`. Neither number identifies an endpoint. The owner checks the current occupant at every visit.

With aligned orders (`h = 0`), one visit decodes, attempts a read and serves output. If a write leads, that slot's read comes last. With different orders, each direction has its own visit. Decoding and output shutdown stay with the write visit. A read that comes before its slot has drained buffered input can rearm on the next sweep. The owner continues after `ErrWouldBlock` unless shutdown intervenes.

A refusal of a prepared read or nonempty SEND sets the next start to the first such position. With no refusal, reset both numbers to zero. One case needs independent progress. If the first position is a refused read, a write posts and another write waits, advance `b` by two modulo `L` and `h` by one modulo `N`. The next writer moves up one turn. The read start `(b − 2h) mod L` stays fixed. A locally completed empty record does not count as a post.

The first eligible nonempty SEND uses the runtime's idle writer context. Other SENDs can use ordinary contexts. Reads can use only ordinary contexts. An SQ refusal leaves the record, offset and context available for retry.

In one uninterrupted sweep, let `f` be free ordinary contexts, `w` be one if the writer is idle and zero otherwise, and `q` be free SQ entries. Assume stable eligibility, available input backing and no other submissions or returns during the sweep. Two counts determine whether a tagged nonempty SEND can post.

- `c = min(q, f + w)` counts possible posts including the writer.
- `a = min(q, f)` counts possible posts by reads alone.

Let `R` and `S` count eligible reads and nonempty sends strictly before the tagged position. Include the same slot’s read only when it comes first. A SEND misses exactly when `R + S ≥ c` and either `a = c` or `S > 0`. An idle writer can therefore serve the first send even when all ordinary contexts are occupied, provided an SQ entry remains. [Admission proof](../proofs/Urex/PumpAdmission.lean)

One free ordinary context and one free SQ entry illustrate the distinction. A receive can use both, leaving an idle writer with no SQ entry. A second SQ entry lets both directions post. An earlier writer or a cancellation that still names it can also keep the reserve busy. [Admission and cancellation tests](../service_internal_test.go)

For slot `i` the distance `d` is `(2i + 2h − b) mod L` for a read and `(2i + 1 − b) mod L` for a write. The front is at distance zero. Keep the tagged direction continuously eligible. Allow supplies to vary between complete sweeps and other offers to vary independently. All bounds below concern admission. They require service of prior completions separately.

**Shared capacity.** If each sweep has `a > 0` or `c = 0`, either direction can miss the whole window exactly when the sum of `c` is at most its initial `d`. Alternation protects the first `c` positions. They contain at most `⌈c / 2⌉ ≤ a` reads. Any miss advances the start at least that far, and offering every direction attains the bound. Even one shared post per sweep therefore suffices within `2N` sweeps. Saving only the slot could let its read take that post on every turn. [Direction order and window proof](../proofs/Urex/PumpCycle.lean)

**Counting writes.** In a sweep with only the reserve usable (`a = 0`, `c = 1`), the first send can post. That protects one position from a send start and two from a read start. For a tagged writer set `k = 1 + (d mod 2)` on those sweeps and `k = c` on all others.

- If `k ≤ d`, subtract `k` from `d`.
- Otherwise count one grant and reset `d` to `L − 1`.

This counts the exact minimum grants over all placements at the initial distance and all competing offers. A refused writer never moves farther back. An earlier grant can cost at most one later grant. A writer in the last physical position attains the minimum. With just the reserve and an SQ entry on each sweep, every continuously eligible writer gets a turn within `N` sweeps. [Grant proof](../proofs/Urex/PumpCycle.lean)

For a queued Framed record, count the sweeps in which its head can post a SEND. If the host completes each posted slice in full and the owner dispatches that completion before the next sweep, a fresh head needs one opportunity for the header and one per committed 8 KiB payload block. An empty frame needs one. A payload of 8,192 bytes needs two, and 8,193 bytes needs three. The final dispatch settles the local receipt. A short positive completion leaves the rest of its slice for another opportunity. [Receipt service proof](../proofs/Urex/ReceiptService.lean)

An empty `ByteStream` record settles on its next eligible visit, even with zero free request contexts. Its successor first becomes eligible for service on a later visit. If a byte follows the empty record, a context available only on the first visit leaves the byte queued. A context available on the second visit lets the pump submit it. [Stream pump](../native_runtime.go) · [Receipt tests](../service_internal_test.go)

For a finite batch on quiet streams, pending reads alone cannot strand output. Whenever the writer is idle and an SQ entry reaches the first eligible nonempty SEND, at least one write can post. Each successful positive completion reduces the bytes left, and each empty record needs only its own visit. This argument assumes continued polling, eventual SQ service for writes, eventual settlement of previous holders and successful host progress.

The [four-peer regression](../byte_stream_test.go) queues `"a"`, an empty record and `"b"` on one stream and `"c"` on another. With four ordinary contexts, all four peers can have quiet reads pending when the pump reaches `"b"`. The writer reserve lets the tail post without waiting for a peer to send or half-close. The same byte order holds with two, three and five ordinary contexts.

### Native receive admission

A read needs a writable buffer before it can use a request context. A local wait for input storage leaves the next start available to another reader. A refused submission keeps the prepared suffix. Only a posted read appears in `RuntimeWorld.ReadingConns`. It stays there through logical close until its target completes.

Only fresh preparation can rotate the active block. Its initialized end stays fixed through refusal, submission and any retry with no bytes. A positive completion appends at that end even when stop has cleared the decoder cursor. This lets the owner recover the exact suffix from the admission throughout the wait. [Receive phases](../proofs/Urex/Receive.lean)

Under the [same assumptions](#native-send-admission), a prepared read misses exactly when `R ≥ a` or `R + S ≥ c`. Reads alone can exhaust ordinary capacity. Sends use the writer reserve first and can help exhaust total capacity. With only reads competing, one ordinary context and one SQ entry per sweep suffice for every continuously eligible reader within `N` sweeps. [Service tests](../service_internal_test.go)

### Reads under unrestricted write contention

A reserve-only sweep (`a = 0`, `c = 1`) can advance writers without taking a turn away from any prepared reader. In particular, a total width of `2N` across sweeps with `a > 0` guarantees submission for every continuously eligible read. Those sweeps can be arbitrarily far apart.

For an exact test, let `d` be the distance to the read at the start of the window. Scan the supplies backwards, starting with `t = 0`.

- On a reserve-only sweep, round `t` up to the next even number, leaving even values unchanged.
- On every other sweep, add `c` to `t`. A sweep with no capacity adds zero.

The reader is guaranteed a post exactly when `t > d`. With an unknown start, the condition is `t ≥ 2N`. Below the threshold there is a pattern of competing offers that keeps the reader waiting. These claims use the [same service assumptions](#native-send-admission).

To see the rounding rule, run the calculation forward. On a shared sweep a miss costs at least `c` positions. On a reserve-only sweep a leading send can post, so the largest possible remaining distance is `d − (d mod 2)`. A front read stays at zero. Offering every direction attains both limits. A suffix that requires distance `t` to miss therefore requires at least the smallest even distance at or above `t` before a reserve-only sweep. [Exact mixed window](../proofs/Urex/PumpCycle.lean)

For example, let both slots offer both directions. Repeat a reserve-only sweep, a sweep with one ordinary context and no reserve, and another reserve-only sweep. Each has one SQ entry.

| Sweep | Slots in read order | Slots in write order | Posts |
| --- | --- | --- | --- |
| Reserve | 0, 1 | 0, 1 | Send 0 |
| Shared | 0, 1 | 1, 0 | Read 0 |
| Reserve, send first | 1, 0 | 1, 0 | Send 1 |
| Reserve | 1, 0 | 0, 1 | Send 0 |
| Shared | 1, 0 | 1, 0 | Read 1 |
| Reserve, send first | 0, 1 | 1, 0 | Send 1 |

Both reads post in the first two periods. The backward test gives `t = 4` even though there are only two shared credits. [Interleaved supply regression](../service_internal_test.go)

### Datagram hosts and protocol drivers

An open datagram host can submit one receive or read-readiness wait per visit. These operations alternate on one request context owned by the host. A receive needs an available input slot and space in the shared submission queue, even when all ordinary request contexts are in use. A quiet socket can keep its receive armed while another host receives a packet. [Receive service](../datagram_runtime.go)

A receive reserves its input slot until completion. Delivering a `PacketView` spends one generation. A retry that produced no view preserves it. Reuse requires callback exit, return of any retained loan and an available next generation. One retained loan can therefore pause receiving if every other slot has exhausted its generations. Checking input availability and outstanding ownership takes constant time per host, including when callers hold every input. [Input ownership](../datagram.go)

In queued mode the host can also submit the FIFO head or its write-readiness wait on a separate host-owned context. Explicit sends and their write-readiness waits use ordinary request contexts. In attempt mode a visit can service one requested cancellation, one write-readiness submission and one producer wait. A closing host services at most one queued output and attempts one cancel per direction. Descriptor close waits for both directions, accepted cancels and callback exit. [Host pump and drain](../datagram_runtime.go) · [Attempt mode](../datagram_attempt.go)

Each sweep visits the scheduled hosts once in registration order. A host leaves the schedule permanently when its visit observes retirement. Output records and retained input loans can keep a host scheduled after its socket closes. Shutdown observes the last return even between sweeps. [Retirement tests](../datagram_internal_test.go)

A driver gets at most one `Step` per sweep while ready or due. `Wake` during `Step` survives a returned `Ready: false`. A stop request suppresses later steps in that round. `Stop` runs at most once per live driver, before its stopping steps. The caller bounds its own callback work and returns any loans it holds. [Driver contract](../driver.go)

The schedule keeps live drivers in registration order. Each service, stop or deadline scan visits at most the drivers live at its start. A parked driver keeps its place. A retired driver leaves the schedule permanently, even if another handler later binds the same receiver. [Retirement tests](../driver_internal_test.go)

A packet producer blocked on capacity can register `WaitWritable` and clear its driver's ready flag. On an open, bound host, `PacketWaitStorage` reports readiness exactly when a valid-size `Borrow` can succeed at that check. Returning an output record at its final generation permanently retires that record. After a send reports `EAGAIN`, a fresh explicit offer needs a free TX direction, SQ entry and ordinary request context. A parked submission waiter also waits for socket writability. `OnWritable` can wake the producer to try again. Another operation may use the capacity before the retry. [Producer waits](../datagram_attempt.go) · [Driver tests](../driver_test.go)

## Stopping and retiring an endpoint

Count every obligation for the exact generation that stopped. An accepted cancel adds a route while discharging the need to submit that cancel. A raw route count can therefore increase during drain. The runtime and datagram hosts share one reserved cancellation context. While busy, further cancels need ordinary contexts. The reserve lets the first cancel obtain a context under ordinary exhaustion. It still needs SQ space. [Cancellation service](../proofs/README.md#servicing-cancellation)

Eventual retirement requires a finite termination plan, continuing owner turns, eventual admission of required control requests, host settlement, terminating callbacks and return of outstanding loans, receipts and workflow handles. Shutdown closes packet hosts and stops drivers, then continues cancellation, CQE dispatch, packet drain and eligible stopping steps. Runtime routes must settle, hosts and drivers must retire, and remaining connection and policy ownership must be released. [Implementation](../runtime.go) · [Progress model](../proofs/README.md#execution-service-and-workflow)

When a callback requests shutdown during `Poll`, that poll and each subsequent poll perform at most one drain round. Idle outstanding work returns `ErrWouldBlock`. The caller can return a handle or wake a driver between rounds. If explicit `Shutdown` returns `ErrDrainTimeout`, outstanding obligations remain live and shutdown can be retried. [Identity and retirement](../agents/core.md#identity-and-retirement)

## Resuming a finite workflow

Poll the runtime and visit each live frame once per bounded round. `ErrMore` schedules another visit, including after an edge back to the same instruction. On `ErrWouldBlock` the frame retains the handle needed by that instruction or by mandatory cleanup. [Recognized instructions](workflow.md) · [Echo owner loop](../examples/workflow/README.md)

| Waiting at | What permits progress |
| --- | --- |
| `Inbox.Take` | A complete message, clean EOF or a terminal error. In assembled mode `OnChunk` must be nil and `OnEnd` reports the end of a direction. Schedule visits for ordinary messages as well. |
| `Framed.Borrow` | A record slot, enough output blocks and policy credit. The frame keeps the message until it can build the record. |
| `Framed.TrySend` | Acceptance transfers the record and leaves submission retries to the native pump. Refusal leaves the record with the frame. A terminal error enters cleanup. |
| Receipt or mandatory return | Observe `Done && Released` for normal receipt handling. During cleanup retry `Return` until it succeeds, then report the saved cause. |

One `Wake` bit can represent several frames. Track all frames due for a visit, or keep a cursor and renew a full sweep after each relevant notice. Return `Ready` while visits remain. A stopped send can trigger `OnReceipt` once for its outcome and again when the host releases backing. A driver that parks after the first callback needs another wake or a deadline to visit that frame again. Receive and borrow waits also need a source of visits. [Driver scheduling](../driver.go) · [Receipt notifications](../proofs/README.md#returning-handles-during-notification)

## Physical deadlines

`Runtime.Run` uses bounded spinning and adaptive backoff, resets the wait after progress, and caps requested sleep by the context deadline, shortest registered timer period, policy and driver budgets. Explicit shutdown bounds parking by the remaining drain budget and driver deadlines. With caller-driven `Poll`, the caller controls parking. Elapsed-time bounds also require limits on callback work, kernel response, consumer returns, clock error and scheduler delay. For an owner that must avoid synchronous name lookup in `Listen` or `Connect`, use a numeric IP address and port. [Runtime waiting](../runtime.go) · [Measuring latency and CPU](../docs/performance.md)
