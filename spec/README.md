# Finite execution contracts

When can an owner reuse a buffer after cancelling a request? The kernel can complete the cancel before the target. Even after the owner consumes both completions, a callback or a caller-held loan can still need the buffer. The lifetime model follows these obligations through release and reuse. The timeout example shows how to consume the two completions in either order. [Lifetime model](Lifetime.tla) · [Timeout example](../examples/temporal-completion/README.md)

## Run the verifier

From the `urex` root, set `TEMPO_SRC` to the absolute path of a compatible [tempo](https://code.hybscloud.com/tempo) checkout. The verifier uses its standalone model checker and proof library, the Go toolchain required by urex, and the Lean toolchain selected by the proof project. The CI workflow identifies a compatible revision. [Installation](../README.md#installation) · [Lean toolchain](../proofs/lean-toolchain) · [CI workflow](../.github/workflows/ci.yml)

```sh
output=$(mktemp -d)
GOWORK=off go -C tools/verify run . -tempo "$TEMPO_SRC" -out "$output/run"
```

The output directory passed to `-out` must be new. The verifier checks the urex proofs and selected Go source, explores the finite models, and checks a Lean certificate for each positive configuration. It records completed configurations in `results.json` and the deliberately incomplete `Safety` run in `limit.json`. [Verifier](../tools/verify/main.go)

Keep the output outside the source trees and private. `inputs.json` inventories filenames and hashes, including non-hidden untracked files under the selected roots. `profile.json` records absolute source paths. Use `-source`, `-spec` and `-proofs` to select alternative inputs and keep them stable during the run. After the verifier succeeds, CI creates a separate `results.json` containing only the name, status, state count and transition count for each configuration.

## Finite models and expected results

| Model | What the positive configurations check |
| --- | --- |
| [Lifetime](Lifetime.tla) | `Safety` checks typed phases, no early release, no target debt after refusal, a target for every accepted cancel, settled retirement and generation-safe reuse. `Progress` and `SilentPeer` also check `RetireFirst` and `RetireSecond`. Each incarnation that stops eventually retires under the service assumptions below. |
| [Assembly](Assembly.tla) | Starting a message reserves its delivery slot. A queued message transfers its outstanding charge to the consumer on `Take`. With two message IDs, one queue slot and at most two spans per message, used spans plus promised spans stay within four. [Physical block bound](../proofs/Urex/Packing.lean) |
| [InputEnd](InputEnd.tla) | Clean EOF leaves queued messages available. Explicit input end discards queued messages, even after EOF. A taken message belongs to its consumer until return. The two-message model preserves `received = queued + held + returned + discarded` and `taken = held + returned`. |
| [Composition](Composition.tla) | Two workflows can both observe a single free credit. Checking it again at claim preserves exclusive ownership. The successful claim preserves the earlier guard observation. |
| [Observation](Observation.tla) | A two-entry observation queue can stay full. Its drop count saturates at two and the next drop sets the overflow flag. Given service for retirement, a stopped endpoint can retire even if the exporter never drains. |

The following configurations succeed as verifier fixtures when the checker produces the specified counterexample. A safety witness reaches a state that violates the named invariant. A liveness witness includes a recurring cycle allowed by the configuration's fairness assumptions.

| Configuration | Expected violation | What the witness shows |
| --- | --- | --- |
| `EarlyRelease` | Safety · `NoEarlyRelease` | After stop, the owner can release storage while an obligation is live. |
| `NoControlReserve` | Liveness · `RetireFirst` | Exhausting ordinary capacity can prevent cancellation of a silent receive. |
| `NoHostService` | Liveness · `RetireFirst` | The host can leave the target pending. |
| `NoLoanReturn` | Liveness · `RetireFirst` | A consumer can keep a loan indefinitely. |
| `ReachAccepted` | Safety · `NoAccepted` | A target request is accepted. |
| `ReachLoan` | Safety · `NoLoan` | A caller holds an input loan. |
| `ReachStop` | Safety · `NoStop` | The first incarnation stops. |
| `ReachRetired` | Safety · `NoRetired` | An incarnation retires. |
| `NoEndReservation` | Safety · `CompletionReserved` | Assembly starts with no room to publish the completed message. |
| `ReturnOnTake` | Safety · `OutstandingCharged` | Taking a message refunds its outstanding charge too early. |
| `NoDiscardAfterEOF` | Safety · `ExplicitEndDiscards` | Queued input survives explicit abandonment after EOF. |
| `DropHeldOnEnd` | Safety · `ConsumerOwned` | Abandonment revokes a consumer's held message. |
| `StaleGuard` | Safety · `Exclusive` | Both workflows claim the same credit. |
| `ReorderedGuard` | Safety · `OrderedGuard` | Observing the guard after the claim changes its value. |
| `BlockingExport` | Liveness · `CleanupIndependent` | Each time the queue fills, retirement becomes disabled. Weak fairness allows this cycle to repeat indefinitely. |

The verifier requires complete exploration and the exact property set for each positive configuration. For each expected violation it checks the property, kind and witness. A separate run of `Safety` with `-max-states 1` must reach one state, report that bound exhausted with exploration incomplete, and exit with code 2. [Fixture definitions and acceptance checks](../tools/verify/main.go)

### Bounds and progress assumptions

`Lifetime` models one endpoint slot and two successive, nonwrapping generations. Host completion, owner consumption and logical result publication are separate transitions. A cancel can succeed, find no target or find one already running. A silent receive can settle in this model once cancellation has been accepted. `Safety` assumes no fairness. The progress configurations assume weak fairness for the combined owner action, callback exit, target and cancel service, and loan return. Weak fairness requires an action that stays enabled to eventually run. [Lifetime definitions](Lifetime.tla) · [Owner service](service.md)

`InputEnd` assumes service for host settlement, close and retirement. After explicit input abandonment and output end, the endpoint eventually closes. Once closed with no held message, it eventually retires. The model allows a consumer to keep a message indefinitely. In the Go implementation, ending input after a drained EOF preserves that EOF. A taken empty message can still hold its record after settled input backing is refunded. [Input-end model](InputEnd.tla) · [Message returns](../proofs/Urex/MessagePins.lean) · [TCP cases](../assembly_end_test.go)

## From model steps to owner operations

| Transition | Go operation or observation |
| --- | --- |
| Reserve, publish, stop | Policy admission, `policyLife.Step` and `policyState.stop` |
| Accept or refuse cancellation | `Runtime.requestCancel` records a separate cancel route on acceptance |
| Consume target or cancel | `Runtime.handleExtCQE` matches the completion to its route. `progressConnClose` revisits outstanding work. |
| Acquire or return a loan | `InputChunk.Retain` and `InputLoan.Return` use the reservation generation |
| Settle, release, retire, reuse | `Framed.settled`, input release and policy finalization account for host use, callbacks and claims. New admission advances the generation. |

The Go adapters exercise refusal, both completion orders and all 24 orders of target completion, cancel completion, loan return and callback exit at the adapter boundary. They supply selected host outcomes. Native tests exercise the socket path. A completion batch can account for several model steps, and a finite certificate applies to the graph explored. [Correspondence tests](../correspondence_test.go) · [Native tests](../native_test.go) · [Service assumptions](service.md)

## What the Go source checks establish

The verifier resolves selected methods and operands in the Go packages used for the build and translates those decisions into Lean obligations. `ReceiptSource.lean` contains the generated declarations. Lean checks them in order as modules and writes the diagnostics to `receipt-lean.txt`. For each source mutation, the changed Go package must compile. The verifier imports the preceding modules whose source is byte-identical and checks the changed declarations through the named theorem. Only a proof failure at that theorem satisfies the control. [Source verification](../tools/verify) · [Proof guide](../proofs/README.md)

### Admission, identity and retained input

First framed admission must fund both ordinary and control reservations. Refusing the second refunds the first. Generations distinguish issued tickets after slot reuse. The completion table keeps a vacancy at the admitted route bound so deletion terminates and preserves lookup through collisions. A target named by a pending cancel keeps its request context until the last matching completion. [Reservation identity](../proofs/README.md#storage-and-reservation-identity) · [Completion routes at close](../proofs/README.md#completion-routes-at-close)

A retained chunk pins its physical block and identifies its own waiter ticket. Writes within the submitted suffix preserve the borrowed bytes. For framed TCP the checker binds `Decode` and `Finish` to the same resident decoder. At EOF a partial header or unfinished payload yields `io.ErrUnexpectedEOF`. [Retained input](../proofs/README.md#retained-input) · [EOF check](../tools/verify/decoder_end.go)

### Send order, callbacks and release

Callers transfer a sealed record on a nil error from `TrySend`. The source check verifies that shutdown returns an empty receipt and that the compiled package initializes `ErrClosed` with a fresh error. It rejects assignments to the sentinel and uses of its address in the checked source. [Output admission checks](../tools/verify/codec_binding_test.go)

A shorter commit retains the record's original reservation. The checked range is 0 through 16,384 payload bytes, with a three-byte header starting at 254. For an ordinary framed send the checks follow the physical block, slice offset, descriptor, address, length and token into the submission. A matched positive completion credits a prefix of that slice under the host contract. [From a sealed record to the socket](../proofs/README.md#from-a-sealed-record-to-the-socket)

At stop, first receipt notifications follow acceptance order. Saving the successor before a callback lets the owner continue even if the callback returns that receipt. An outstanding head can report its result while its backing is still in use. `Return` requires both `Done` and `Released` and refunds that receipt's own reservation. Separate checks cover error reporting during nested sends and the dispatch boundary for deferred shutdown. [Returning handles during notification](../proofs/README.md#returning-handles-during-notification) · [Error reporting](../tools/verify/send_report.go) · [Dispatch](../tools/verify/dispatch.go)

For the service performed on each owner turn, see the [service contract](service.md). For JSON workflows lowered to owner-local Go frames, see the [recognized workflow fragment](workflow.md).
