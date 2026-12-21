# Run one operation and drain its owner

This runner submits a no-op to a [`takt.Loop`](https://code.hybscloud.com/takt) backed by `io_uring` and prints the result. The same owner can also run cancellable operations. A computation can finish before its outstanding kernel requests settle, so the runner drives both lifetimes.

Run it from the repository root on supported Linux. [Build requirements](../../README.md#installation)

```sh
go run ./examples/runner
```

The program prints `[0]` when `l.Run()` returns the no-op’s result. The remaining calls govern the ring’s lifetime. After `l.Drain()`, the owner closes admission and services any outstanding requests. Only once they settle does it release its request contexts and call `r.Stop()`. [Example source](main.go)

## Requests and cancellations

The owner reserves one kernel request context for each of its *M* operation slots, plus one for cancellation. Even when all ordinary slots are full, there is a context available to request cancellation. The cancel and its target each produce a completion if accepted. Each operation record keeps its token until those obligations settle, and typed Go fields keep caller-supplied buffers reachable for ordinary sends and receives. [Request owner](owner.go) · [Observe both completions](../temporal-completion/README.md)

Stopping closes admission, abandons scalar delivery and starts bounded cancellation and completion processing. The target’s terminal result and every control reference to it must settle before its identity can be reused. If observation fails, the owner delivers already-fetched replies first, retains outstanding requests and buffer roots, and retries cleanup. A permanent fault can keep it in that loop. The caller owns the socket descriptors and final ring destruction.

One serialized owner drives this exclusive ring. Ordinary service fetches events when its event queue is empty. After stop it disposes of them directly. The ring’s context pool has the capacity of its submission queue, so holding *M* + 1 contexts also bounds outstanding submissions. The direct path uses a typed call. The adapter produces a scalar when it resumes the computation. [Owner tests](owner_test.go) · [Native observation failure on amd64](fault_amd64_test.go)

## Accepted sockets

The multishot accept example in the tests preallocates target and cancellation contexts and bounds unclaimed file descriptors. Every successful accept gives the binding a descriptor, including the last event on a route. On overload the binding closes the new descriptor and reports an event error. On abandonment it closes both unclaimed and late arrivals. [Accept binding](stream.go) · [Accept tests](stream_test.go)

Call `take(fd)` once while the binding still holds the descriptor. After transfer, the application owns the descriptor even when the route ends. Discard saved copies of the event. If the application closes fd 7 and the same route later accepts a new socket as fd 7, replaying the old event can claim the new socket.

## Moving the owner to another worker

The handoff example transfers the same execution object between serialized workers. Its pending continuations, backing storage, deadline and remaining service obligations travel with it. The workers must retain the same native owner, and tokens, route generations and frontier epochs must stay within their ranges. Selected buffers, polling a shared ring and sends with early buffer release each need their own ownership rules. [Handoff test](handoff_test.go) · [Public loop adapter](../../agents/surfaces/loop-backend.md)
