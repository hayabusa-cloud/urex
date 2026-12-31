# Serve a guarded two-byte reply

The server accepts exactly two bytes per TCP connection. It echoes the first byte and flips each bit of the second. In hexadecimal, a request of `07 35` produces the reply `07 ca`. The client closes only its write side so the server can verify the length. A short request or one with extra bytes ends the exchange without a reply.

Start the server from the repository root on supported Linux.

```sh
go run ./examples/guarded-runtime -listen 127.0.0.1:9000
```

In a second terminal, run the client command below. `printf` converts the octal escapes `\007` and `\065` into two bytes. OpenBSD netcat’s `-N` closes the client’s write side when standard input ends. The client keeps reading so `od` can display the reply in hexadecimal.

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

The client prints `07 ca` and the server exits. Run the server again for each exchange. Without `-listen`, the program only constructs the handler.

The exchange has a one-minute deadline. If it expires after the runtime accepts the write, the server still collects the result and returns the receipt before reporting the timeout.

## Follow one reply

After reading `07 35`, the server still needs to know whether another byte follows. `ByteStream` reports bytes and the end of input (EOF) separately. [`tempo.Both(requestPrefix{}, inputEnded(false))`](https://code.hybscloud.com/tempo) gives two observers the same events. Each observer advances with `Step` and exposes its state through `Observe`.

The first observer remembers the first two bytes or marks the request as too long. The second records EOF. Together they distinguish `07 35` followed by EOF from `07 35 00` followed by EOF, however TCP splits the reads. This small state is the *residual* of the input history. It holds just what the server needs to interpret the next event. [Request history](reply.go) · [Observable states and transitions](https://ir.cwi.nl/pub/48)

Once the length is known, two local [sess](https://code.hybscloud.com/sess) roles compute the reply. The following code uses the request from the command above.

```go
request := [2]byte{0x07, 0x35}
front := sess.ExprSendThen(request, sess.ExprRecvBind(sess.ExprCloseDone[[2]byte]))
worker := sess.ExprRecvBind(func(q [2]byte) kont.Expr[struct{}] {
	q[1] = ^q[1]
	return sess.ExprSendThen(q, sess.ExprCloseDone(struct{}{}))
})
reply, _ := sess.RunExpr(front, worker)
```

`front` sends the request and waits for the result. `worker` receives the request and sends the transformed value back. These complementary operations illustrate *session duality*. Each send has a matching receive of the same type, in the same order. [Structured communication](https://doi.org/10.1007/BFb0053567)

At this point `reply` is the Go value `[2]byte{0x07, 0xca}`. Sending those bytes to the TCP client is a separate operation. You can change the local computation without changing the socket code, as in the [sensor lookup](../../README.md#run-the-lookup-service).

## What happens when the write has to wait

The server describes the write with [`kont.ExprPerform`](https://code.hybscloud.com/kont). [`takt.Step`](https://code.hybscloud.com/takt) pauses at that operation and returns a *suspension*. It holds the requested write and the continuation to run when a result arrives. The server may inspect or offer the same suspension several times. Resuming or discarding it consumes it once. [Write operation and dispatcher](reply.go) · [Algebraic effect handlers](https://www.research.ed.ac.uk/en/publications/handlers-of-algebraic-effects/)

The two reply bytes stay fixed while permission to send them can change. On every attempt, `replyWriter.offer` reads the current grant with `Policy.Local`. If [`view.PendingIf`](https://pkg.go.dev/code.hybscloud.com/cove/step#View.PendingIf) authorizes the write, [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) passes it to the writer on the goroutine that drives `Runtime.Poll`. [Context-dependent computation](https://doi.org/10.1016/j.entcs.2008.05.029) · [Service loop](main.go)

If `ByteStream.Borrow` returns [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), the server keeps the original suspension. Once space is available, it checks permission again. The worker has already computed the reply and runs only once. [Retry a write](../../agents/skills/retry-a-write.md)

When `ByteStream.TrySend` accepts the record, the operation resumes with a `*urex.Receipt`. The same goroutine calls `Observe` as it polls. Once `Done` and `Released` are both true, `peerServer.finish` checks the result and calls `Receipt.Return` even if the send failed. This server needs one result slot for its one write. Concurrently outstanding writes would each need their own slot.

| What the owner observes | What it does next | What the TCP client reads |
|---|---|---|
| The only output record is in use | Keep the suspension. There is no receipt yet. | No reply yet. |
| Capacity returns and permission still holds | Offer the pending write again. Once accepted, track the receipt through `Done` and `Released`, return it and end output. | `07 ca`, then EOF on success. |
| Capacity returns after the grant was revoked | Discard the pending suspension and end output. | EOF without a reply. |
| The grant is revoked after `TrySend` has accepted the record | Continue observing the existing receipt and return it once the payload is released and the outcome is known. | The accepted reply can still arrive. |

Canceling the caller’s wait just after acceptance leaves the reply queued for transmission. Aborting the endpoint at the same point, before the first poll, stops the queued write. In both cases the owner must return the receipt.

The command above starts with permission to send. The [loopback tests](reply_test.go) hold the only output record to force a refusal, change permission before or after acceptance and exercise both forms of interruption.

```sh
go test -v -count=1 -timeout 120s -run '^TestGuardedPeer(Reply|Interrupted)$' ./examples/guarded-runtime
```
