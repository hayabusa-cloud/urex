# Owner service and progress

A receive can stay pending on a silent socket across any number of polls. If closing the endpoint depends on cancelling that receive, the owner needs space to submit the cancel and completions for both requests. Caller-held input must also be returned before retirement. [Lifetime model and assumptions](README.md#bounds-and-progress-assumptions)

## One poll turn

With `Policy` enabled, an uninterrupted `Runtime.Poll` advances closing connections and timers, reaps a batch of completions, refreshes raw-idle observations for positive stream I/O, and expires due policy deadlines. It then dispatches the batch, retries pending work, pumps native streams and datagrams, steps eligible drivers, and finishes deferred policy retirement. Without `Policy`, pending retries precede the reap. Stop or error can cut the round short. A guard can still expire an endpoint at submission or delivery. [Runtime loop](../runtime.go) · [Policy deadlines](../policy_deadline.go)

Even on a turn with no completion, advancing a closing connection or timer, admitting or retiring deferred pending work, expiring a policy deadline, advancing native stream or datagram work, stepping an eligible driver, or accepting a callback stop request whose initial drain round has no error counts as progress. A refused retry stays pending. After accept or connect, the runtime attempts the first receive. While native input is open, the pump retries the same writable suffix and block generation after refusal or a retryable completion with no bytes. An accepted receive keeps that suffix until its target completes. Ending input in the opening callback leaves output usable. [Native stream pump](../native_runtime.go)

### Work per turn

For the fixed native stream profile, let `N` be the resident capacity, `R` the number of physical completion-route slots and `C` the maximum batch of completion queue entries (CQEs). Each resident has a decode quantum `Q`, input block count `I`, message capacity `M` and output record count `O`. The estimates count visits, probes and primitive attempts on the serialized owner.

| Work | Bound and condition |
| --- | --- |
| Closing connections | The initial close sweep visits at most `N × R` route slots. The close check at the end of target dispatch can add up to `C × R` slot visits per batch. Each new cancel also requires submission and route-table updates. |
| CQE observation and dispatch | Each pass visits at most `C` entries. Dispatch recycles eligible terminal contexts before callbacks. A pending cancel retains its target context. The handoff checks the recorded peer token and target identity. |
| Deadline expiry | At most `MaxExpired` due entries per pass. The heap holds at most `3N` entries. Removing an entry takes logarithmic heap depth, and stopping an endpoint disarms at most three deadlines. |
| Pending work and native pump | Each retry pass visits the current pending entries. The pump visits all `N` slots. An eligible framed resident gets at most `Q` decoder calls and one attempt each to receive, send the head record and finish output. Receive rotation can search `I` blocks. |
| Stop and retirement | Discard walks up to `M` message slots and `O` output records per resident. Callers keep their taken messages and accepted receipts. At dispatch exit the policy can visit up to `N` queued residents and finalize those with zero claims. |

A buffered neighbor can use its full decode quantum, and a refused receive can remain pending, while later residents still get a visit. Admission to a contended submission queue (SQ) requires a slot to become available to that request. Count table probes, nested close scans, guard-triggered aborts, timers and application callbacks wherever they run. The visit bounds follow the Go loops. The lifetime model takes owner service as a premise. [Service regression](../service_internal_test.go) · [Route lookup and deletion](../proofs/README.md#completion-routes-at-close)

The stream pump visits resident slots in increasing order and tries each receive before the queued send. Consider an uninterrupted sweep with a queue head that stays eligible and needs a nonempty SEND. Assume ordinary request contexts are the only limit and only the pump's receives and sends draw from that pool during the sweep. The send is posted exactly when the free contexts at the start outnumber the eligible requests ahead of it. Count eligible receives and nonempty wire sends at earlier slots, plus the target's own eligible receive. For zero-based slot `i`, `2(i + 1)` free contexts suffice for every readiness pattern. When every slot through `i` needs both a receive and a nonempty SEND, all those contexts are needed. [Admission proof](../proofs/Urex/PumpAdmission.lean)

Even one resident can keep rearming its receive while its send stays queued if each sweep has just one free context. With two free contexts and no competing resident, both directions can submit in the same sweep. [Native regression](../service_internal_test.go)

For a queued Framed record, count the sweeps in which its head can post a SEND. If the host completes each posted slice in full and the owner dispatches that completion before the next sweep, a fresh head needs one opportunity for the header and one per committed 8 KiB payload block. An empty frame needs one. A payload of 8,192 bytes needs two, and 8,193 bytes needs three. The final dispatch settles the local receipt. A short positive completion leaves the rest of its slice for another opportunity. [Receipt service proof](../proofs/Urex/ReceiptService.lean)

An empty `ByteStream` record settles on its next eligible visit, even with zero free request contexts. Its successor first becomes eligible for service on a later visit. If a byte follows the empty record, a context available only on the first visit leaves the byte queued. A context available on the second visit lets the pump submit it. [Stream pump](../native_runtime.go) · [Receipt tests](../service_internal_test.go)

For a finite batch of accepted writes on `N` open byte streams with quiet inputs, `N + 1` ordinary request contexts available to those streams suffice to settle every receipt. Each stream can hold one pending read. The bound assumes continued polling, available SQ entries, eligible writes and eventual positive progress on each submitted SEND. If all `N` contexts already hold quiet reads, even one queued byte can wait indefinitely.

Below that bound, a larger pool can change which write gets through. In the four-peer test, three contexts let the second stream's SEND return a context just as the first stream reaches its final byte. Four contexts let the owner reap both opening SENDs together. On that visit it retires the first stream's empty record and posts two quiet reads. Its final byte then waits until a peer half-closes. Five contexts leave room for that byte while all four reads are pending. [Four-peer regression](../byte_stream_test.go)

### Datagram hosts and protocol drivers

An open datagram host can submit one receive or read-readiness wait per visit. These operations alternate on one request context owned by the host. A receive needs an available input slot and space in the shared submission queue, even when all ordinary request contexts are in use. A quiet socket can keep its receive armed while another host receives a packet. [Receive service](../datagram_runtime.go)

A receive reserves its input slot until completion. Delivering a `PacketView` spends one generation. A retry that produced no view preserves it. Reuse requires callback exit, return of any retained loan and an available next generation. One retained loan can therefore pause receiving if every other slot has exhausted its generations. Checking input availability and outstanding ownership takes constant time per host, including when callers hold every input. [Input ownership](../datagram.go)

In queued mode the host can also submit the FIFO head or its write-readiness wait on a separate host-owned context. Explicit sends and their write-readiness waits use ordinary request contexts. In attempt mode a visit can service one requested cancellation, one write-readiness submission and one producer wait. A closing host services at most one queued output and attempts one cancel per direction. Descriptor close waits for both directions, accepted cancels and callback exit. Retirement also checks output ownership and retained input loans. Each sweep visits at most the number of registered hosts. [Host pump and drain](../datagram_runtime.go) · [Attempt mode](../datagram_attempt.go)

A driver gets at most one `Step` per sweep while ready or due. `Wake` during `Step` survives a returned `Ready: false`. A stop request suppresses later steps in that round. `Stop` runs at most once per driver, before its stopping steps. Each service, stop or deadline scan visits at most the number of registered drivers. The caller bounds its own callback work and returns any loans it holds. [Driver contract](../driver.go)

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
