# Serve a guarded two-byte reply

The client sends two bytes, closes its write side, and keeps reading. Once the server knows the request is exactly two bytes long, it echoes the first byte and flips the bits of the second. A short request or one with extra bytes ends the exchange without a reply.

Start the server from the repository root on supported Linux.

```sh
go run ./examples/guarded-runtime -listen 127.0.0.1:9000
```

In a second terminal, send the bytes `07 35`. OpenBSD netcat’s `-N` closes the client’s write side when standard input ends. The client keeps reading so `od` can display the reply.

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

The client prints `07 ca` and the server exits. The server sets a one-minute deadline for the exchange. If the deadline expires after write admission, the server still collects and returns the receipt before reporting the timeout. Running the command without `-listen` just constructs the handler.

## Follow one reply

After `07 35` arrives, the server still has to allow for a third byte. `ByteStream` reports bytes and input EOF separately. The owner feeds each event to `tempo.Both(requestPrefix{}, inputEnded(false))`. Each component implements `Step`, which advances its state, and `Observe`, which reads it. The prefix component keeps the first two bytes or records excess input. The EOF component records that input has ended. Together they distinguish `07 35` followed by EOF from `07 35 00` followed by EOF, even across different TCP reads. This is a residual of the input history, the state needed to decide what later events mean. [Request history](reply.go) · [Observable states and transitions](https://ir.cwi.nl/pub/48)

Once the request is complete, two local roles compute its reply. The front role sends a two-byte value and expects a two-byte answer. The worker receives, transforms, and sends. Here is the exchange with the input from the command above.

```go
request := [2]byte{0x07, 0x35}
front := sess.ExprSendThen(request, sess.ExprRecvBind(sess.ExprCloseDone[[2]byte]))
worker := sess.ExprRecvBind(func(q [2]byte) kont.Expr[struct{}] {
	q[1] = ^q[1]
	return sess.ExprSendThen(q, sess.ExprCloseDone(struct{}{}))
})
reply, _ := sess.RunExpr(front, worker)
```

`reply` is the Go value `[2]byte{0x07, 0xca}`. The two roles have complementary send and receive actions. This is the session-duality principle. The application pairs the roles with matching types and order. A separate operation offers the resulting bytes to the TCP socket. [Structured communication](https://doi.org/10.1007/BFb0053567)

## What happens when the write has to wait

The owner represents that wire operation with `kont.ExprPerform`. Stepping it yields a suspension containing the operation and its continuation, the computation to run once a result is supplied. The owner may inspect or offer a pending suspension repeatedly. Resuming or discarding it consumes it once. [Write operation and dispatcher](reply.go) · [Algebraic effect handlers](https://www.research.ed.ac.uk/en/publications/handlers-of-algebraic-effects/)

Before each offer the owner reads the current grant from `Policy.Local`. `cove.CheckSuspensionExpr` checks the requirement in that context and pairs the permitted suspension with the grant. `takt.AdvanceSuspension` then asks the writer to dispatch it on the goroutine driving `Runtime.Poll`. The bytes and EOF already observed stay true while the write waits. Whether sending is permitted can change. [Context-dependent computation](https://doi.org/10.1016/j.entcs.2008.05.029) · [Service loop](main.go)

The result of the write operation is a `*urex.Receipt`. Before acceptance, the owner has a suspension it can retry or discard. After acceptance, it has a receipt it must return. This server issues one write, so it keeps one result slot in the operation. Concurrently outstanding writes would each need their own slot.

| What the owner observes | What it does next | What the TCP client reads |
|---|---|---|
| The only record is occupied when `Borrow` is tried | Keep the same suspension. No receipt has been issued. | No reply yet. |
| Capacity returns and the grant still holds | Offer the pending write again. After `TrySend` accepts it, keep its receipt through `Done` and `Released`, return it, then end output. | `07 ca`, then EOF on a successful run. |
| Capacity returns after the grant was revoked | Discard the pending suspension and end output. | EOF without a reply. |
| The grant is revoked after `TrySend` has accepted the record | Continue observing the existing receipt and return it once the payload is released and the outcome is known. | The accepted reply can still arrive. |

Canceling the caller's wait and aborting the endpoint have different effects. Immediately after acceptance, before the first poll, cancellation leaves the reply queued for transmission. An endpoint abort at the same point stops the queued write. Both paths must return the receipt. [Loopback tests](reply_test.go)

```sh
go test -v -timeout 120s -run '^TestGuardedPeer(Reply|Interrupted)$' ./examples/guarded-runtime
```
