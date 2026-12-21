# Follow a message through an echo workflow

This workflow echoes one framed message at a time. The transport admits payloads up to 16 KiB. The application chooses which to echo. An 8,192-byte message gets a reply, while an 8,193-byte message reaches the workflow and takes its abort branch. After a reply, the peer can send another request or close its write side and read to EOF. [Seven-node graph](echo.json) · [Generated Go frame](echo.go)

Run the loopback test from the repository root on supported Linux. It sends an empty message, the word `request` and an 8 KiB payload, then closes the client’s write side.

```sh
go test -v -run '^TestWorkflowEchoAndEOF$' .
```

The three subtests run generated Go, a direct implementation and an interpreter. Each must return exactly the bytes sent, in order, and finish with no resources charged to the connection. [Loopback test](../../workflow_test.go)

## Drive a connection

Enable whole-message input with `FramedOptions.Messages` on the `Framed` instance bound to the runtime. Give its policy capacity for incoming messages, output records and receipts. Keep one zero-initialized `workflow.Echo` per admitted endpoint. On the runtime owner, poll for I/O and call `Step(framed, policy, endpoint)` once per live frame each round. [Sizing the framed transport](../../docs/native.md#capacity)

| `Step` result | What the owner does |
|---|---|
| `ErrMore` | The frame advanced one node. Visit it again next round. |
| `ErrWouldBlock` | The frame is waiting. Continue servicing the other frames. |
| `nil` | The workflow completed normally. |
| Other error | Cleanup has finished. The result gives the reason the workflow terminated. |

Keep the same binding and endpoint until the frame finishes. Give the frame exclusive access to its inbox and receipts. A receipt callback can arrive before the payload storage is released, so keep visiting frames that hold a receipt or are waiting for input or output capacity.

After an idle round, use bounded pauses and adaptive [`iox.Backoff`](https://code.hybscloud.com/iox). Bound the whole pause, including jitter, by `Policy.NextDeadline` and the chosen idle ceiling. Let callbacks and pure operations finish. Reset a frame only after a terminal `Step` result and the end of any borrows into its state. [Owner service](../../spec/service.md#resuming-a-finite-workflow)

## Ownership across a retry

The build step copies the message into provider-owned output storage. Each ordinary advance checks its resume guard again. Inbox delivery and `TrySend` also enforce their own guards against the current local policy. The owner must keep the check and claim together, without an intervening callback. The policy supplies the deadline and any local permission used by a guard.

On denial, expiry or abort, the frame returns the message or record it still owns. If the send was accepted, the frame keeps the receipt until both `Done` and `Released` are true. Mandatory cleanup can run after permission to send has been revoked.

## Change the workflow

To check the existing Go file against its graph, run the recognizer. On success it reports both file hashes and `nodes=7`. [Workflow format](../../spec/workflow.md)

```sh
GOWORK=off go -C tools/workflow run . -in ../../examples/workflow/echo.json -check ../../examples/workflow/echo.go
```

The checker accepts up to 256 reachable nodes and scalar locals of type `int`, `uint64` or `bool`. The supported operations are receive, length, build, send, receipt, end and abort. The checker tracks message, record and receipt ownership along every edge and at joins. Each `Step` executes at most one node, even in a cycle. The generated code uses a program counter and a fixed frame.

After changing the graph, regenerate its Go file and run the generator tests from the repository root.

```sh
GOWORK=off go -C tools/workflow run . -in ../../examples/workflow/echo.json -out ../../examples/workflow/echo.go
GOWORK=off go -C tools/workflow test -timeout 120s ./...
```

The emitter checks its output with a restricted-Go recognizer before writing it. The separate `-check` command reads an existing file without invoking the emitter. It compares bindings, instructions, branch operands, ordered guards and ownership-specific cleanup with the graph, and rejects extra executable declarations. Compile and test the resulting code against the selected dependencies. [Recognized Go fragment and assumptions](../../spec/workflow.md)

For a cost comparison, the direct implementation and interpreter use the same native operations, polling schedule, single-node steps and return rules as the generated code. The interpreter reads the graph and advances suspensions through [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt). The benchmark measures a 32-byte round trip. [Direct implementation](../../workflow_direct_test.go) · [Interpreter](../../workflow_interpreted_test.go) · [Benchmarks](../../docs/performance.md)
