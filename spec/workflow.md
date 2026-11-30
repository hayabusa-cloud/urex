# Recognized workflow fragment

A finite workflow describes what one owner can do with a framed message. The graph fixes the next operation and the kind of handle the frame must keep between calls. To check the echo implementation against its graph, run this from the `urex` root. [Echo graph](../examples/workflow/echo.json) · [Go frame](../examples/workflow/echo.go)

```sh
go -C tools/workflow run . -in ../../examples/workflow/echo.json -check ../../examples/workflow/echo.go
```

## Graph and ownership

The JSON object names the Go `package`, an exported frame `name`, the policy's `local` type (`int`, `uint64` or `bool`), and an array of 1 through 256 `nodes`. Execution starts at node 0 with no handle. Every node must be reachable, every edge must name an existing node, and all incoming edges at a node must agree on the kind of handle held. The `uint16` program counter reserves 256 for completed retirement. Node 255 is an ordinary instruction, including when it holds a receipt. [Graph checker](../tools/workflow/main.go)

| `op` | Required fields besides `op` | Ownership and transition |
| --- | --- | --- |
| `receive` | `next`, `eof` | Start empty. On `Inbox.Take` success keep the message and follow `next`. On clean EOF follow `eof` empty. An empty open inbox leaves the frame waiting here. |
| `length` | `max`, `next`, `else` | Keep the message. Follow `next` if its length is at most `max`, otherwise `else`. The bound is 0 through 16,384 bytes. Repeated tests read the same message length. |
| `build` | `next` | Borrow output for the message length and copy exactly those bytes in segment order, up to the configured message limit. Commit the record, return the message and follow `next`. A refused borrow leaves the message with the frame. |
| `send` | `next` | Offer the record with `TrySend`. Acceptance transfers the record, gives the frame a receipt and follows `next`. A refused offer leaves the record with the frame. |
| `receipt` | `next` | Wait for `Done && Released`. Return the receipt and advance to `next` empty. A recorded send error enters stop after the return. |
| `end` | None | Start empty. End output, then input. Successful completion returns `nil`. |
| `abort` | None | From any ownership state, stop the endpoint with `ErrClosed` and perform the cleanup for that state. |

In the echo graph, a message of at most 8,192 bytes reaches `build`, `send` and `receipt`, then returns to `receive`. A larger message goes to `abort` while still owned, so cleanup returns it. Clean EOF reaches `end` empty. Two branches may join at a `send` when both hold a record. If one branch has already sent its record, it now holds a receipt and the graph checker rejects the join. [Echo graph](../examples/workflow/echo.json)

## Stepping and retirement

Start with a zero-valued frame. Give one owner exclusive use of its inbox and handles. Keep the same frame, framed provider, policy and endpoint generation until retirement. `Step` first returns the saved result if retired, then services mandatory cleanup if stopping. Otherwise it checks `ResumeFrontier` against the current policy and runs at most one instruction. `ErrMore` requests another turn even for a self-loop. `ErrWouldBlock` requires a later visit to the same counter. [Scheduling a frame](service.md#resuming-a-finite-workflow)

A terminal primitive error or failed guard saves the cause, marks the frame as stopping and calls `Abort` before attempting cleanup. Cleanup bypasses the guard. An empty frame can finish immediately. A held message or unaccepted record is returned once. A held receipt stays in the frame while `Return` reports `ErrWouldBlock`. The first successful return lets the frame finish with the original cause. The program counter selects which return to call. The frame stores the concrete handle to pass to it. [Cleanup rules](../tools/workflow/recognize.go) · [Cleanup proof](../proofs/README.md#workflow-state-and-cleanup)

## What recognition establishes

The checker parses the candidate Go file independently of emission. It checks the Linux build constraint, unaliased imports, exact frame fields, and the `Step`, `stop` and `retire` methods. It reads integer operands from the candidate and compares them with the graph. Ordinary comments, whitespace and equivalent spellings of integer operands are accepted. Ordinary dispatch has one case per instruction. Cleanup may group literal counters with the same required return, as the echo does for nodes 1, 2 and 6. Duplicate or missing required labels, a default clause, fallthrough or a changed return fail recognition. Recognition runs before the program executes. [Recognizer](../tools/workflow/recognize.go) · [Recognition tests](../tools/workflow/recognize_test.go)

The lowering theorem compares ordered primitive calls and their cost for any fixed weighting of those calls under the same modeled inputs. Applying the result to Go assumes the recognized bindings, the primitive contracts and the compiler. Other package files must preserve those bindings and the frame's ownership discipline. Elapsed time and allocations require measurements of the compiled program. [Workflow assumptions](../proofs/README.md#workflow-assumptions) · [Performance guide](../docs/performance.md)
