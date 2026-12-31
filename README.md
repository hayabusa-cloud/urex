# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Asynchronous network services and file I/O in Go on Linux.

**English** | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

## Overview

`urex` is an asynchronous I/O runtime for Go that uses the Linux `io_uring` interface for TCP, UDP and file operations.

`Runtime` serves many connections on one goroutine. Its event loop submits operations to the kernel and calls your handlers as results arrive.

With the default TCP API, you can handle events directly or describe a protocol as a sequence of reads and writes on one connection. [`EffHandler`](#from-a-callback-to-a-protocol) resumes the protocol as data arrives and writes complete. While the protocol waits, the loop serves other connections. You can [test the same protocol without a socket](#try-the-protocol-without-a-socket) by supplying the results yourself.

To manage the buffers you send over TCP, choose `ByteStream` or `Framed`. When `TrySend` accepts a record, the runtime takes ownership and returns a [receipt](#buffers-and-retries). The receipt reports the local write outcome and buffer release separately. During shutdown, a write can fail while the kernel is still using the buffer.

If you manage socket or file I/O directly, [`Backend`](#choosing-an-io-api) gives you a token for each accepted request so you can match it to its result.

[TCP echo server](#a-tcp-echo-server) · [Lookup service](#run-the-lookup-service) · [UDP packets](#tcp-messages-and-udp-packets) · [File reads](#reading-a-file) · [Examples by task](examples/README.md)

## Installation

The examples require Go 1.27 or later and Linux 6.18 or later with `io_uring` enabled. Check the [platform requirements](#platform-support) for your architecture and locked memory limit.

Open two terminals on the same machine. In the server terminal, create the `echo` module.

```sh
mkdir echo
cd echo
export GOWORK=off
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## A TCP echo server

In `echo`, save the [complete example](examples/echo/README.md#run-the-server) as `main.go`. This excerpt shows how the echo server starts and stops.

```go
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := serve(ctx); err != nil && err != context.Canceled {
		log.Fatal(err)
	}
}

func serve(ctx context.Context) error {
	echo := urex.NewEchoHandler(nil)
	return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
}
```

`main` passes a context to `serve` so Ctrl+C can stop the server. In `serve`, `NewEchoHandler(nil)` creates the echo handler and `ListenAndServe` runs the event loop.

In the **server terminal**, run the program from `echo`. It listens on `127.0.0.1` at port `9000` and waits silently for connections.

```sh
go run .
```

In the **client terminal**, connect with OpenBSD netcat (`nc`).

```sh
nc 127.0.0.1 9000
```

Type `hello` and press Enter. Most terminals show `hello` twice, first as input and then as the server’s reply.

Leave the first client connected. In a third terminal, run the same `nc` command, type `world` and press Enter. Only the second client gets `world` back. Press Ctrl+C in the server terminal to close both connections. If either client is still waiting for input, press Ctrl+C there too.

### How the server handles a connection

1. When a client connects, the runtime accepts the socket and calls `HandleAccept` with a `Conn` that identifies the connection.
2. When data arrives, `HandleData` receives the same `Conn` and a byte slice valid only for the duration of the callback. The echo handler asks the runtime to send a copy back on that connection.
3. Once the local write completes, the runtime calls `HandleWritten` with the connection and byte count. The client can keep sending data on that connection.

Both clients share the event loop’s goroutine. Keep each [callback](handler.go) short and nonblocking so other clients can make progress.

## From bytes to messages

TCP can split one line across reads. `HandleData` might receive `"he"` and then `"llo\n"`. To count lines, look for the newline (`\n`) sent by pressing Enter.

Add *middleware* to assemble complete lines before the handler sees them. In `main.go`, add `"fmt"` to the imports. Keep `main` and replace only the body of `serve`.

```go
echo := urex.NewEchoHandler(nil)
var lines int
mux := new(urex.ServeMux)
mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
mux.Handle(echo)
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(mux, splitLines)

err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
fmt.Printf("lines=%d\n", lines)
return err
```

`urex.Apply` places `splitLines` before the `ServeMux`. Each time `LineBoundary` finds a newline, the mux passes the complete line to the handlers in registration order. The counter runs first, then the echo handler sends the line back, newline included.

The second read completes `hello` and a blank line. The decoder saves `"by"` until the next read completes `bye`.

| Bytes in this read | Lines delivered to the mux | Total count |
|---|---|---|
| `"he"` | None yet | 0 |
| `"llo\n\nby"` | `"hello\n"` and `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

Restart with `go run .` and reconnect with `nc 127.0.0.1 9000`. Send `hello`, a blank line and `bye`. After all three replies, press Ctrl+C in the server terminal to see `lines=3`. [Counting server](docs/middleware/README.md#count-and-echo-lines) · [Wire formats](docs/middleware/README.md#matching-the-wire-format)

## From a callback to a protocol

With the line decoder in place, the handler can treat each line as a request. This *protocol* turns `hello` into `HELLO`, sends the reply and waits for the local write to finish before processing the next line.

In `main.go`, remove `"fmt"` if you added it for the counter. Add `"bytes"` and [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) to the imports. Replace the body of `serve` again.

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

Restart with `go run .` and reconnect with `nc 127.0.0.1 9000`. Send `hello` and `bye` on separate lines. The server replies `HELLO` and `BYE` and keeps the connection open. Press Ctrl+C to stop the server.

The function passed to `NewEffHandler` runs once per accepted connection. It returns a [`kont.Eff`](https://code.hybscloud.com/kont) describing the protocol for `conn`.

`EffRequestReplyProtocol` calls `bytes.ToUpper` once per line. To customize the reply, pass your own `func([]byte) []byte`. Return a nonempty reply to continue or `nil` to close the connection. [Request/reply example](examples/request-reply/README.md)

Both lines can arrive in one read as `"hello\nbye\n"`. While the protocol waits for the local write of `"HELLO\n"` to finish, `EffHandler` queues a copy of the second line. When `HandleWritten` resumes the protocol, the next receive can use that copy immediately. [Queued input](effhandler_internal_test.go)

### Try the protocol without a socket

For connection `1`, supply `"hello\n"` as the read result and inspect the proposed reply. Then report that all six bytes, including the newline, were written.

[`kont.Reify`](https://code.hybscloud.com/kont) turns the protocol into an expression you can run one operation at a time. [`kont.StepExpr`](https://code.hybscloud.com/kont) runs it up to the first receive. The result, `recv`, is a *suspension*. It holds the pending operation and the code that will run when you supply the result.

Create `protocol_test.go` next to `main.go`. Use `package main` and import `"bytes"`, `"fmt"`, [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) and `"code.hybscloud.com/urex"`. Put the following code inside `func Example()`.

```go
protocol := urex.EffRequestReplyProtocol(1, bytes.ToUpper)
_, recv := kont.StepExpr(kont.Reify(protocol))

_, send := recv.Resume([]byte("hello\n"))
reply := send.Op().(urex.SendDataOp).Data
fmt.Printf("%q\n", reply)

_, next := send.Resume(len(reply))
fmt.Printf("%T\n", next.Op())
next.Discard()
// Output:
// "HELLO\n"
// urex.RecvDataOp
```

Run `go test -run '^Example$' .` in `echo`. Go compares the two printed lines with the `// Output:` comment. On success, the test reports `ok`.

Each call to `Resume` supplies one result and takes the protocol to its next operation. Inspect the proposed write with `send.Op()`, then check the type of the operation that follows the write.

| Call | What the protocol does next | Expected output |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | Prepares the uppercase reply. | `"HELLO\n"` |
| `send.Resume(len(reply))` | Waits for the next line. | `urex.RecvDataOp` |

A suspension can be resumed only once. Each `Resume` in this test returns a new suspension. The test stops after one reply, so `next.Discard()` releases the unused receive. [Protocol tests](protocol_test.go)

### One exchange per connection

This protocol echoes the first chunk it reads and closes the connection when the write completes. Without a line decoder, that chunk may be only part of a line.

Keep [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) in `main.go` and remove `"bytes"` if you added it for the uppercase example. Replace the body of `serve` with this code.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` passes the first chunk to the function. `SendThen` waits for the local write to finish before running `PerformClose`.

Restart the server with `go run .`. In the client terminal, use OpenBSD netcat to send one byte.

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` sends `x` without a newline. The server echoes the byte and closes the connection, so `wc -c` prints `1`. Repeat the command to open a new connection. [Echo one chunk, then close](examples/effect-protocol/README.md)

For examples that describe both sides of an exchange, see [Client and server](examples/client-dual/README.md) and [Local sessions](examples/session-workflow/README.md).

## A reply after input EOF

The [guarded TCP server](examples/guarded-runtime/README.md#follow-one-reply) expects exactly two bytes followed by the end of input (EOF). The client sends `07 35` (hexadecimal), closes its write side and keeps reading.

`ByteStream` reports data and EOF separately. Once EOF confirms the length, the server flips the bits of the second byte and replies with `07 ca`.

Now use those two bytes as a sensor key. For `07 35`, the lookup returns a reading of 42. The server puts a status byte before the reading so the client can distinguish a value of zero from an unknown key.

### Run the lookup service

1. In `echo`, create a `lookup` directory and copy the guarded server’s [`main.go`](examples/guarded-runtime/main.go) and [`reply.go`](examples/guarded-runtime/reply.go) into it.
2. In `lookup/reply.go`, find `prepareReply`. Replace the entire assignment from `worker :=` through the anonymous function’s closing `})` with [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess).
3. Append this code to `lookup/reply.go`. When `ok` is true, the reply contains a zero status byte followed by the reading.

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

Stop the previous server with Ctrl+C. In the server terminal, start the lookup service from `echo`. Send the query within one minute of startup.

```sh
go run ./lookup -listen 127.0.0.1:9000
```

In the client terminal, send the key with `printf`. The octal escapes `\007` and `\065` produce the bytes `07 35` in hexadecimal. OpenBSD netcat’s `-N` closes the write side when input ends, and `od` displays the reply in hexadecimal. [OpenBSD netcat manual](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

In the reply `00 2a`, `00` means the key exists and `2a` is the hexadecimal encoding of 42.

The server exits after one query. To try another key, restart it and change the second octal escape (`\065`) in the client command.

| Second escape | Key | Reply | Meaning |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | The reading is 42 (hex `2a`). |
| `\066` | `07 36` | `00 00` | The reading is zero. |
| `\067` | `07 37` | `01 00` | The key is missing. |

### How a reading reaches the client

These excerpts trace the key `07 35` to the reply `00 2a`. No further edits are needed.

#### Recognize the complete key

`OnData` can deliver the key in pieces. Even after two bytes, a third might follow. Only `OnEnd` confirms the final length.

In [`reply.go`](examples/guarded-runtime/reply.go), [`tempo.Both`](https://code.hybscloud.com/tempo) passes each event to two observers. One tracks the key and its length. The other tracks whether input has ended. Here the two bytes arrive in separate reads.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

`Step` returns the next state. In the result of `h.Observe()`, `input.Left` holds the key and its length, and `input.Right` indicates EOF.

| Event | Key so far | Input ended | Next action |
|---|---|---|---|
| First read | `07` | No | Wait for the second byte. |
| Second read | `07 35` | No | Wait for EOF to confirm the length. |
| Input EOF | `07 35` | Yes | Look up the reading. |

The server reaches the same state whether `07 35` arrives in one read or two. It keeps only the key, its length and the EOF flag, so the runtime can release each input chunk as soon as `OnData` returns.

#### Prepare the reply once

`wireReply.prepareReply` uses [sess](https://code.hybscloud.com/sess) to connect two local roles. `front` sends the key to `worker`, which calls `lookup` and sends the result back.

```go
input := h.Observe()
if !input.Right || input.Left.length != 2 {
	return nil
}
front := sess.ExprSendThen(input.Left.bytes, sess.ExprRecvBind(sess.ExprCloseDone[[2]byte]))
worker := sess.ExprRecvBind(lookup)
r.body, _ = sess.RunExpr(front, worker)
_, pending := takt.Step(kont.ExprPerform(r))
return pending
```

[`sess.RunExpr`](https://code.hybscloud.com/sess) runs the local exchange and stores `00 2a` in `r.body`. The next step is to send that reply to the client. [`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) describes the socket write and [`takt.Step`](https://code.hybscloud.com/takt) suspends the computation just before the write. The server saves the suspension as `pending`.

In the uppercase example, the send resumed with a byte count after the local write completed. Here the suspension has type [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont). It resumes with a receipt as soon as the runtime accepts the reply. The receipt tracks the write from then on.

#### Check permission on each attempt

The reply is ready, but the client’s permission can still change. Each time the [event loop](examples/guarded-runtime/main.go) calls `replyWriter.offer`, `policy.Local` reads the current permission. [`step.Observe`](https://pkg.go.dev/code.hybscloud.com/cove/step#Observe) pairs it with the pending write in a fresh `view`. If `view.PendingIf` confirms access, the writer immediately passes `view` to [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) on the same goroutine.

```go
grant, live := policy.Local(w.endpoint)
if !live {
	return nil, pending, urex.ErrClosed
}
view := step.Observe(*grant, pending)
if !view.PendingIf(func(g bool) bool { return g }) {
	return nil, pending, nil
}
receipt, next, err := takt.AdvanceSuspension(w, view)
return receipt, next.Suspension, err
```

The writer calls `ByteStream.Borrow`, copies the reply into the buffer, seals it with `Commit` and offers the record to `TrySend`. On acceptance, [takt](https://code.hybscloud.com/takt) resumes the computation with the receipt. As the server polls, it calls `receipt.Observe()` to track the outcome and byte count.

In the example above, the server has permission to send and its only output buffer is free. The [guarded server tests](examples/guarded-runtime/reply_test.go) also cover a busy buffer. In that case, `Borrow` returns [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) and the server keeps `pending`. On retry, it builds a fresh `view` and checks permission again without repeating the lookup.

The example uses fixed readings. With a live sensor, the reading might rise from 42 to 43 during the wait. A successful retry still sends `00 2a`, the original reading of 42. If permission was revoked before the retry, the server discards the pending write and the client sees EOF without a reply. [Permission changes and retries](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### Check the same write twice

You can try both permission decisions without starting the server. Create `lookup/lookup_test.go` alongside `reply.go`. Use `package main` and import `"fmt"`, [`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) and [`"code.hybscloud.com/cove/step"`](https://pkg.go.dev/code.hybscloud.com/cove/step). Put this code inside `func Example()`.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07, 0x35})
h = h.Step(inputEvent{end: true})

var r wireReply
pending := r.prepareReply(h)
defer pending.Discard()

allow := func(grant bool) bool { return grant }
for _, grant := range []bool{true, false} {
	ok := step.Observe(grant, pending).PendingIf(allow)
	fmt.Printf("% x %t\n", r.body, ok)
}
// Output:
// 00 2a true
// 00 2a false
```

From `echo`, run `go test -run '^Example$' ./lookup`. Both checks see `00 2a`. The first allows the write and the second denies it. Checking permission leaves the write pending, so the test can check twice and discard once.

Once `TrySend` succeeds, a later permission change cannot recall the write. The server keeps polling until it can return the receipt, even if the one-minute deadline expires.

## Buffers and retries

In the echo server, the input slice is valid only during `HandleData`. `Runtime.Send` copies the bytes it accepts, so you can reuse the send buffer as soon as the call returns.

`HandleWritten` reports how many bytes were written locally. If you need to know when the peer has processed a message, have it send an acknowledgment.

Both `Runtime.Send` and `ByteStream.Borrow` can return `ErrWouldBlock` from [iox](https://code.hybscloud.com/iox). Who retries depends on whether the runtime has already accepted the bytes.

| Call | Result | What to do next |
|---|---|---|
| `Runtime.Send` | `nil` | The runtime queued the write or submitted it to the kernel. Track completion in `HandleWritten`. |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | The runtime accepted the bytes. Let `Poll` retry submission while the connection stays open. Resending can duplicate the write. |
| `Runtime.Send` | `ErrSendQueueFull` | The runtime refused the write before copying. If the data fits within `MaxPendingSendBytes`, retry after `HandleWritten` on this connection and check the result. Split larger payloads only if the protocol allows it. |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | You have no draft yet. Keep the data and retry the borrow when capacity is available. |

If the echo server’s send queue fills up, the built-in handler calls `HandleError` with `ErrSendQueueFull` before `HandleData` returns. The example leaves `HandleError` empty, so the chunk is silently dropped. To retry in your own handler, save a bounded copy before returning.

The lookup service uses `ByteStream`. With either `ByteStream` or `Framed`, `Runtime.Send` returns `ErrFramedOnly`. Call `Borrow` for a writable buffer, fill it and call `Commit` to seal a `Record`. Pass the record to `TrySend`. If the call fails, you still own the record. Retry it when appropriate or release it with `Record.Return`.

On success, `TrySend` transfers the record to the runtime and returns a `Receipt`. Call `Observe` as you poll. Once `Done` is true, `Err` is final. The payload byte count (`Written`) can still increase until `Released` confirms that the runtime has finished using the buffer. When both flags are true, check the result and call `Receipt.Return` once to free the record slot, even if the write failed. [Send receipts](docs/native.md#output) · [Retry a write](agents/skills/retry-a-write.md)

## Assigning players to rooms

A local write can succeed even if the client never receives the reply. In the [room service](examples/match/README.md), [`dispatch`](dispatch/example_test.go) maps a request code or path to an action. [`lobby`](lobby) tries to seat the player and saves the decision, including refusals. If a player repeats the last request on the same live session and the retry passes authorization, the server returns the original decision.

Use [`lobby.NewWithPolicy`](lobby/example_test.go) to favor the least occupied open room or choose another placement policy.

Joining a room can change which players see one another, even when nobody moves. [`interest`](interest/examples/scene/README.md) computes the view for each player. [Follow a request through two TCP loops](examples/lobbytcp/README.md) · [Compare the players’ views](examples/roomview/README.md)

### An invitation policy

Suppose the first player can join freely. While anyone is seated in the lobby, a new player needs an invitation. In [`ExampleRequireEffects`](lobby/example_test.go), only player 9 has one.

| Player | Players seated before the request | Invitation check | Example output |
|---|---|---|---|
| 7 | 0 | Skipped | `7 true` |
| 8 | 1 | No invitation | `8 false` |
| 9 | 1 | Invited | `9 true` |

Player 8 never takes a seat, so the count is still one when player 9 asks to join.

`lobby.History` uses [tempo](https://code.hybscloud.com/tempo) to update the count after each committed membership change. A [kont](https://code.hybscloud.com/kont) expression reads that count and asks about an invitation only if someone is seated. The handler receives a [`cove.View`](https://code.hybscloud.com/cove) pairing the question with the candidate, so it can check the player’s ID.

### Retrying a request after a lost reply

Suppose a player requests a seat with sequence 1 and code `0x2101`. The server returns `PoolFull`, but the reply gets lost. A seat then opens up. The client retries its last request on the same live session, using the equivalent path `/match/fill`. If the player is still authorized, the server returns the original `PoolFull` decision. A new request with sequence 2 can take the seat. [Request identity](examples/match/README.md#retry-under-another-name)

<a name="design-principles"></a>

## Choosing an I/O API

The echo server uses `ListenAndServe` to drive the `Runtime` loop. The lookup service calls `Poll` directly. Both follow the [Proactor pattern](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf). You submit an operation and later handle its result, called a *completion*.

| API | How your application uses it |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Handle connections, packets and timers in callbacks. The runtime manages the sockets it accepts. |
| [`Backend`](agents/surfaces/backend.md) | Submit individual operations, such as reading a file, and match each completion to its request by token. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Let a [`takt.Loop`](https://code.hybscloud.com/takt) resume a suspended computation when its I/O completes. [Example runner](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | Subscribe once to receive a series of events, such as successive connections on a listener. |

### Running your own loop

To configure the loop yourself, create a runtime with `NewRuntime`, add a listener with `Listen` and call `Run`. For a TCP client, start the connection with `Connect` and send the first request from `HandleConnect`. With the default TCP handler API, use `RegisterTimer` to trigger `HandleTicked` periodically, for example to report a request count.

To integrate with an existing loop, call `Start` once and `Poll` on each turn. When an idle `Poll` returns [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), do other work or wait before polling again. Call `Shutdown` on the same goroutine when you finish. If it returns `ErrDrainTimeout`, retry `Shutdown` on that goroutine. [Manual polling](examples/discard/README.md) · [Connection policies](docs/policy.md)

### TCP messages and UDP packets

The lookup service uses `ByteStream` because its protocol defines the wire format. For length-prefixed messages, use `Framed`. It prefixes each payload with its length in the `framer.BinaryStream` format so the receiver can identify message boundaries. Both APIs let the server reply after the client finishes writing. [Framed peers](examples/native-framed/README.md) · [Byte streams](docs/transports.md#raw-streams)

UDP preserves datagram boundaries, so a sensor can send one reading per datagram. In `DatagramOptions.OnPacket`, the argument `view` is a borrowed `PacketView`. Check `view.Info().Truncated` before treating `view.Bytes()` as a complete reading. `view.Info().Peer` gives the sender’s address. To keep the packet, call `Retain` during the callback and release the resulting loan with `Return` when you finish.

Create the packet handler with `NewDatagrams` and install its `Middleware()` before constructing the runtime. Then pass the file descriptor of a bound UDP socket to `BindFD`. The runtime takes ownership on success. If the call fails, you still own the descriptor. [UDP setup](docs/transports.md#addressed-datagrams) · [Packet exchange](examples/README.md#observe-packet-boundaries)

### Reading a file

For a file read, you can submit the operation directly with `Backend`. Suppose you’re scanning a file and occasionally need to look ahead. Reading at an explicit offset leaves the scan position unchanged.

Start at the beginning of a file containing `abcdefghijklmnop`. Submit one `ReadOp` at a time with a four-byte buffer. An `Offset` of `-1` reads from the current position and advances it. Other valid offsets count bytes from zero at the start of the file. In the third read, look ahead to `m` at offset `12`. The next ordinary read still starts at `i`.

| `Offset` | Bytes read | Next position for the scan |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

Keep the token returned by a successful `Backend.Submit`. Pass a nonempty slice to `Backend.Poll(completions)`. An idle poll returns `(0, nil)`. For `(n, nil)`, match every `Completion.Token` in `completions[:n]` to its request before submitting more work. A new operation can reuse any token in that batch.

Keep the file open and leave the buffer untouched until the read completes. Check the completion’s `Err` before using `Value.Res` as the number of bytes read. [File examples](operation_test.go) · [Resource lifetimes](agents/INDEX.md)

## Platform support

Supported architectures are amd64, arm64, riscv64 and loong64. The default arm64 build requires FEAT_LSE2. For production builds and benchmarks, use the Go compiler with `atomix` intrinsics to inline atomic operations. [Compiler releases](https://github.com/hayabusa-cloud/go/releases)

Each ring registers 64 MiB of buffers by default. Set the locked-memory limit (`RLIMIT_MEMLOCK`) high enough to cover the buffers and kernel queues for all rings running under the same account. [Sizing examples and benchmarks](docs/performance.md#locked-memory)

Inspired by [sox](https://code.hybscloud.com/sox).

## License

[MIT License](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
