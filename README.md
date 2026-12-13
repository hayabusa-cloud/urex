# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**English** | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

`urex` is a Go runtime for asynchronous network I/O on Linux. One goroutine drives the `io_uring` loop and calls your handlers as operations complete. While a write is in flight on one connection, the loop can handle reads on another.

## A TCP echo server

The built-in echo handler writes each chunk back on the same connection. In `func serve(ctx context.Context) error`, use `NewEchoHandler(nil)` to let `ListenAndServe` bind it to the runtime it creates.

```go
echo := urex.NewEchoHandler(nil)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

Run the complete program, then connect from a second terminal with `nc 127.0.0.1 9000`. Type `hello` and press Enter to see it echoed. Ctrl+C in the server terminal stops it. [Installation](#installation) · [Complete program](examples/echo/README.md#run-the-server)

## From bytes to messages

TCP can split one line across reads or deliver several lines in one read. To count and echo complete lines, add `fmt` to the program’s imports and replace the `return` above with this code.

```go
var lines int
mux := new(urex.ServeMux)
mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
mux.Handle(echo)
handler := urex.Apply(mux, urex.MessageBoundaryMiddleware(urex.LineBoundary()))

err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
fmt.Printf("lines=%d\n", lines)
return err
```

`ServeMux` implements `Handler`, so `Apply` can wrap it with `Middleware` that recognizes complete lines. When `he` and `llo\n` arrive in separate reads, `ServeMux` receives `hello\n` in one call. It invokes its data callbacks in registration order. The counter advances first, then the echo handler gets the same line, newline included.

Send `hello`, a blank line, and `bye`, pressing Enter after each. Once all three echoes arrive, stop the server. It prints `lines=3`. [Counting server](docs/middleware/README.md#count-and-echo-lines) · [Uppercase replies](examples/request-reply/README.md) · [Wire formats](docs/middleware/README.md#matching-the-wire-format)

`Framed` sends and receives messages in the `framer.BinaryStream` format. The prefix gives the payload length, so an empty message occupies one byte (`0x00`). Use `ByteStream` when your protocol defines its own encoding. With either transport, your server can still reply after a clean input EOF. [Framed peers](examples/native-framed/README.md) · [A reply after EOF](examples/guarded-runtime/README.md) · [Byte streams and datagrams](docs/transports.md)

UDP preserves each datagram’s boundary and sender address, including for an empty payload. [Packet examples](examples/README.md#observe-packet-boundaries)

## Buffers and retries

The input slice passed to `HandleData` is valid for the duration of the callback. For nonempty TCP writes, `Runtime.Send` copies the bytes it accepts, so you can reuse your own send buffer as soon as the call returns.

| Call | Result | What to do next |
|---|---|---|
| `Runtime.Send` | `nil` | The runtime queued the write or submitted it to the kernel. Track completion in `HandleWritten`. |
| `Runtime.Send` | `iox.ErrWouldBlock` | The runtime accepted the bytes. Let `Poll` retry submission while the connection stays open. Resending can duplicate the write. |
| `Runtime.Send` | `ErrSendQueueFull` | The runtime refused the write before copying. If the data fits within `MaxPendingSendBytes`, retry after `HandleWritten` on this connection and check the result. Split larger payloads. |
| `ByteStream.Borrow` | `iox.ErrWouldBlock` | You have no draft yet. Keep the data and retry the borrow when capacity is available. |

The built-in echo handler reports `ErrSendQueueFull` to `HandleError` and drops that chunk. To retry in your own handler, save a bounded copy before returning from `HandleData`. `HandleWritten` reports a completed local write. If you need to know that the peer processed the message, have it send an acknowledgment.

A sealed `Record` stays yours until `Framed.TrySend` succeeds. On success, call `Observe` on the returned `Receipt`. `Done` means the local result (`Err`) is final. The payload byte count (`Written`) can still grow until the runtime releases the blocks (`Released`). Call `Receipt.Return` once both flags are set.

An empty frame has a header but no payload. Even if a send fails with `Written == 0`, the peer may have received the entire empty message. [Send receipts](docs/native.md#output) · [What the peer can receive](examples/native-framed/README.md#what-the-receiver-can-see-after-a-failed-send)

<a name="design-principles"></a>

## Choosing an I/O API

In the Proactor model, you submit an operation and handle its completion later. Choose an API by who drives the loop and how your code receives the result. [The Proactor pattern](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)

| API | What your code controls |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Handle TCP connections, UDP datagrams, and timers. Let `Run` drive the loop, or call `Start` and `Poll` yourself. The runtime owns accepted sockets. Keep callbacks brief. |
| [`Backend`](agents/surfaces/backend.md) | Submit one-shot operations and match completions by token. Keep ordinary I/O buffers live until you observe the operation’s completion. A successful `AcceptOp` or `OpenAtOp` gives you a file descriptor to transfer or close. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Let a `takt.Loop` resume a suspended computation when a one-shot operation completes. To use `Loop.Drain` early, record native tokens at `LoopBackend.Submit` and keep each buffer live through its target completion. |
| [`StreamBackend`](agents/surfaces/stream.md) | Subscribe once for repeated accepts or reads. Check `HasValue` even on the final event (`More == false`). A receive with `Value.HasBuffer` reports the buffer group and ID, even on error. Transfer or close every accepted socket. |

Use the [task index](agents/INDEX.md) to check which resources your code owns and when it can release them. [Connection policies](docs/policy.md) · [Examples by task](examples/README.md)

## From a callback to a protocol

To echo just one chunk and close the connection, import `code.hybscloud.com/kont` and replace the body of `serve` in the original TCP echo server.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`NewEffHandler` starts a `kont.Eff` for each accepted connection. `RecvBind` supplies the first chunk. `SendThen` defers the close described by `PerformClose` until the local write completes. [Echo one chunk, then close](examples/effect-protocol/README.md)

Now suppose a client sends a two-byte sensor key over TCP and closes its write side. A third byte would invalidate the request, so the server waits for input EOF before looking up the reading in memory. `ByteStream` can still send the reply. If the server has to wait for a buffer, it keeps the result and rechecks its send permission on the next attempt.

| What you need to do | How to do it |
|---|---|
| Recognize a complete key · [`tempo`](https://code.hybscloud.com/tempo) | Pair the key and EOF states with `tempo.Both`. In `OnData`, use `Step` to keep up to two bytes and mark excess input. In `OnEnd`, record EOF for `urex.Input`. Read both states with `Observe`. |
| Describe the lookup and its reply · [`sess`](https://code.hybscloud.com/sess) | Pair the request handler’s `sess.ExprSendThen` with the worker’s `sess.ExprRecvBind`. For the reply, the worker sends and the handler receives. `sess.RunExpr` returns a result for each local role. Give the handler’s result to the socket writer. |
| Wait for room to send · [`kont`](https://code.hybscloud.com/kont) | Represent the write of the computed value with `kont.ExprPerform` and get its suspension with `takt.Step`. If `ByteStream.Borrow` returns `iox.ErrWouldBlock`, keep the suspension. On the next attempt you can send the same value without repeating the lookup. |
| Enforce the current send permission · [`cove`](https://code.hybscloud.com/cove) | Before each attempt, read the endpoint’s grant with `Policy.Local` and check the pending write with `cove.CheckSuspensionExpr`. Discard the suspension if the endpoint has gone away or the grant has been revoked. |

Pass your dispatcher and the checked suspension to `takt.AdvanceSuspension` on the goroutine driving `Runtime.Poll`. Once `ByteStream.TrySend` accepts the record, keep the receipt even if permission changes. Call `Receipt.Return` after both `Done` and `Released`.

### Run the lookup service

Create a `lookup` directory in your application module and copy the guarded TCP example’s `main.go` and `reply.go` into it. Add the table and function below at package scope in `reply.go`. In `prepareReply`, replace the definition of `worker` with `worker := sess.ExprRecvBind(lookup)`. [Server](examples/guarded-runtime/main.go) · [Protocol](examples/guarded-runtime/reply.go)

```go
var readings = map[[2]byte]byte{
	{0x07, 0x35}: 42,
	{0x07, 0x36}: 0,
}

func lookup(key [2]byte) kont.Expr[struct{}] {
	reply := [2]byte{1, 0}
	if value, ok := readings[key]; ok {
		reply = [2]byte{0, value}
	}
	return sess.ExprSendThen(reply, sess.ExprCloseDone(struct{}{}))
}
```

From `lookup`, start the server with `go run . -listen 127.0.0.1:9000`. In a second terminal, use OpenBSD netcat to send the key and close the client’s write side. [OpenBSD netcat manual](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

The command sends key `07 35` and prints `00 2a`. The status byte `00` means the key exists, and `2a` is the reading, 42 in decimal. Restart the server for each query. Change the second octal escape to `\066` for key `07 36` (stored zero, `00 00`) or `\067` for key `07 37` (missing, `01 00`).

If the key has the wrong length or the send permission is revoked before a retry, the client reads EOF without a reply. [Retry and revocation](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait) · [Running a computation with takt](examples/runner/README.md)

## Retrying a request after a lost reply

In the [room protocol](examples/match/README.md), a player requests a seat in pool 0. The [lobby](lobby) returns `PoolFull`, but the reply never arrives. A seat opens up before the retry.

The first request uses code `0x2101`. The retry uses the path `/match/fill`. With [dispatch](dispatch/example_test.go), you can register both names for one action or use either alone.

The server checks permission again. If the player is still authorized, repeating request 1 in the same session returns the original `PoolFull`. A new request with sequence 2 can take the seat. See [how joining a room changes who can see whom](examples/testdata/roomview/README.md) even when nobody moves.

With [lobby.NewWithPolicy](lobby/example_test.go), you can favor the least occupied open room or require an invitation while any player is seated.

## Installation

```sh
go get code.hybscloud.com/urex
```

Use Go 1.27 or later on Linux 6.18 or later with `io_uring` enabled. Supported architectures are amd64, arm64, riscv64, and loong64. The default arm64 build requires FEAT_LSE2. For production builds and benchmarks, use the Go compiler with `atomix` intrinsics to inline atomic operations. [Compiler releases](https://github.com/hayabusa-cloud/go/releases)

Allow 64 MiB of locked memory per default ring, or 128 MiB for two framed peers running under the same account. [Benchmark setup and measurements](docs/performance.md)

Inspired by [sox](https://code.hybscloud.com/sox).

## License

[MIT License](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
