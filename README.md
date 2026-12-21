# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Asynchronous network services and file I/O in Go on Linux.

**English** | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

## Overview

Package `urex` is a Go library for building TCP and UDP services and performing asynchronous file I/O on Linux with `io_uring`.

Imagine a server that receives one command per line. One client has sent half a command, another is waiting for a reply, and a third has just connected. A single goroutine can serve all three. It runs the `Runtime` event loop, which submits I/O to the kernel and calls your handlers as operations complete.

Start with an echo handler that sends back the bytes it receives. Add middleware to collect those bytes into lines, then give each connection a protocol that answers one command at a time. The event loop stays the same.

A client can send a sensor key in pieces, and the reading can change while the server waits to reply. In the [lookup service](#run-the-lookup-service), the server uses [tempo](https://code.hybscloud.com/tempo) to recognize a complete request and looks up the reading once. If the write has to wait, [kont](https://code.hybscloud.com/kont) keeps the original reply pending. Before each attempt, [cove](https://code.hybscloud.com/cove) checks whether the client may still receive it.

For direct control over individual file or socket operations, use [`Backend`](#choosing-an-io-api).

[TCP echo server](#a-tcp-echo-server) · [UDP packets](#tcp-messages-and-udp-packets) · [File reads](#reading-a-file) · [Examples by task](examples/README.md)

## Installation

The examples require Go 1.27 or later and Linux 6.18 or later with `io_uring` enabled. Check the [platform requirements](#platform-support) for your architecture and locked memory limit.

In an existing Go module, run `go get code.hybscloud.com/urex`. To follow the examples from scratch, open two terminals on the same machine. Use the first for the server and the second for the client. In the server terminal, create a module for your examples.

```sh
mkdir echo
cd echo
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## A TCP echo server

An echo server sends back whatever you type. In the `echo` directory, save the [complete example](examples/echo/README.md#run-the-server) as `main.go`. Copy the whole file, including the imports. The two functions below show how it works.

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

`main` passes a context to `serve` so Ctrl+C can stop the server. With `NewEchoHandler(nil)`, `ListenAndServe` creates the runtime and connects it to the handler for you.

**Server terminal** — Run the program from `echo`. It listens on port `9000` on your own machine (`127.0.0.1`) and waits silently for connections.

```sh
go run .
```

**Client terminal** — Use OpenBSD netcat (`nc`) as your TCP client. It sends what you type to the server and displays the reply.

```sh
nc 127.0.0.1 9000
```

Type `hello` and press Enter. In a typical terminal you’ll see `hello` twice. The first line is what you typed and the second is the server’s reply.

Leave this client connected. Open a third terminal, run the same `nc` command, type `world` and press Enter. Only the new client gets `world` back. Press Ctrl+C in the server terminal to close both connections. If `nc` is still waiting for input in either client terminal, press Ctrl+C there too.

### How the server handles a connection

1. When a client connects, the runtime accepts the socket and calls `HandleAccept` with a `Conn` that identifies the connection.
2. When bytes arrive, `HandleData` receives that same `Conn` and a slice of bytes. The echo handler passes both to `Runtime.Send` and returns so the loop can serve other clients.
3. Once the local write completes, the runtime calls `HandleWritten` with the connection and byte count. The client can keep sending data on that connection.

The event loop runs one callback at a time. Keep each one brief so the loop can serve other clients. [Handler events](handler.go)

## From bytes to messages

Suppose you want to count the lines clients send. Counting calls to `HandleData` would count TCP reads. One read might contain just `"he"` and the next `"llo\n"`. Together they make one line. Here `\n` represents the newline you send by pressing Enter.

Use *middleware* to collect the bytes into complete lines before they reach the handler. In `main.go`, add `"fmt"` to the imports. Keep `main` and the signature of `serve`. Replace only the code inside `serve` with the following.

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

`splitLines` collects bytes until `LineBoundary` finds a newline. `urex.Apply` puts that step before the `ServeMux`, which calls the handlers in the order you registered them. For each complete line, the counter runs first and the echo handler sends the line back, newline included.

Here is one way TCP might deliver `hello`, a blank line and `bye`. The second read finishes `hello`, delivers the blank line and leaves `"by"` for the next read.

| Bytes in this read | Lines delivered to the mux | Total count |
|---|---|---|
| `"he"` | None yet | 0 |
| `"llo\n\nby"` | `"hello\n"` and `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

Run `go run .` again and reconnect with `nc 127.0.0.1 9000`. Type `hello` and press Enter. Press Enter again to send a blank line, then type `bye` and press Enter. After all three replies, press Ctrl+C in the server terminal to see `lines=3`. Press Ctrl+C in the client terminal if it’s still waiting. [Counting server](docs/middleware/README.md#count-and-echo-lines) · [Wire formats](docs/middleware/README.md#matching-the-wire-format)

## From a callback to a protocol

Now let each line be a request. The server should turn `hello` into `HELLO`, send the reply and wait for another line. That sequence is the *protocol*. Keep the same line decoder and change what happens to each line.

In `main.go`, remove `"fmt"` if you added it for the counter. Add `"bytes"` and [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) to the imports. Replace the body of `serve` again.

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

Restart the server with `go run .` and reconnect with `nc 127.0.0.1 9000`. Type `hello` and `bye`, pressing Enter after each. Keep the connection open to read `HELLO` and `BYE`. `bye` is just another request. When you’re done, press Ctrl+C in the server terminal and in the client terminal if it’s still waiting.

`EffRequestReplyProtocol` receives a line, applies `bytes.ToUpper`, sends the result and waits for the next line. To change the service, supply your own function of type `func([]byte) []byte`. [Request/reply example](examples/request-reply/README.md)

`NewEffHandler` calls the function once per connection. `conn` identifies the client. The function returns a [`kont.Eff`](https://code.hybscloud.com/kont) describing what to do next. While one connection waits for I/O, the loop can serve another.

Both lines can arrive in a single read as `"hello\nbye\n"`. If the second line arrives while the protocol is waiting for the local write of `"HELLO\n"` to finish, `EffHandler` queues a copy of that line. When `HandleWritten` resumes the protocol, its next receive can use the queued line immediately. [Queued input](effhandler_internal_test.go)

### Try the protocol without a socket

You can play the part of the runtime in a test. Give the protocol `"hello\n"`, inspect the reply it wants to send, then tell it that all six bytes were written. The last byte is the newline. Use `1` as a stand-in for the connection ID.

[`kont.Reify`](https://code.hybscloud.com/kont) turns the protocol into an expression you can run one operation at a time. [`kont.StepExpr`](https://code.hybscloud.com/kont) runs up to the first receive. The result `recv` is a *suspension*. It holds the operation that is waiting and the code that will run when you supply its result.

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

The first `Resume` supplies the bytes a client would send. `send.Op()` lets you inspect the proposed write. The second `Resume` supplies a byte count. The program prints the type of the next operation so you can check that the server is ready to receive again.

| Call | What the protocol does next | Expected output |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | Prepares the uppercase reply. | `"HELLO\n"` |
| `send.Resume(len(reply))` | Waits for the next line. | `urex.RecvDataOp` |

Each suspension can be resumed once. Here each call to `Resume` returns a new suspension. The test stops after one reply, so `next.Discard()` releases the unused receive. [Protocol tests](protocol_test.go)

### One exchange per connection

To close after a single reply, tell the protocol what to do after the write. This version echoes the first chunk of bytes it reads, which may be only part of a line.

Keep [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) in `main.go` and remove `"bytes"` if you added it for the uppercase example. Replace the body of `serve` with this code.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` supplies the bytes to the function. `SendThen` waits for the local write to complete before running `PerformClose`.

Restart the server with `go run .`. In the client terminal, use OpenBSD netcat to send one byte.

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` sends a single byte, `x`, without a newline. The server echoes it and closes the connection. When the reply ends, `wc -c` prints the number of bytes it received, `1`. Run the command again to see that the server still accepts new connections. [Echo one chunk, then close](examples/effect-protocol/README.md)

You can use the same approach to describe both sides of an exchange. [Client and server](examples/client-dual/README.md) · [Local sessions](examples/session-workflow/README.md)

<a name="design-principles"></a>

## Choosing an I/O API

The examples so far let `ListenAndServe` run the event loop. Underneath, `urex` follows the [Proactor pattern](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf). You submit an operation and handle its result later. That result is called a *completion*. Choose how you want to receive it.

| API | How your application uses it |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Handle connections, packets and timers in callbacks. The runtime manages the sockets it accepts. |
| [`Backend`](agents/surfaces/backend.md) | Submit individual operations, such as reading a file, and match each completion to its request by token. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Let a [`takt.Loop`](https://code.hybscloud.com/takt) resume a suspended computation when its I/O completes. [Example runner](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | Subscribe once to receive a series of events, such as successive connections on a listener. |

### Running your own loop

Create a runtime with `NewRuntime`, add a listener with `Listen` and call `Run` to drive the loop. For a TCP client, `Connect` starts the connection and you can use `HandleConnect` to send the first request. With the default TCP handler API, `RegisterTimer` can trigger `HandleTicked` periodically to report a request count.

If your application already has an event loop, call `Start` once and `Poll` on each turn. When an idle `Poll` returns [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), do other work or wait before polling again. Call `Shutdown` on the same goroutine when you finish. [Manual polling](examples/discard/README.md) · [Connection policies](docs/policy.md)

### TCP messages and UDP packets

For binary messages over TCP, `Framed` prefixes each payload with its length in the `framer.BinaryStream` format. The receiver can tell where one message ends and the next begins. If your protocol defines its own encoding, `ByteStream` lets you work with the bytes directly. Both let the server reply after the client finishes writing. [Framed peers](examples/native-framed/README.md) · [Byte streams](docs/transports.md#raw-streams)

A sensor can send one reading per UDP packet. The server receives each datagram separately, along with the sender’s address. In `DatagramOptions.OnPacket`, the callback argument `view` is a `PacketView`. Use `view.Bytes()` to read the payload and `view.Info().Peer` to identify the sender. To keep the packet after the callback, call `Retain` and release the resulting loan with `Return` when you finish.

Create the packet handler with `NewDatagrams`, install its `Middleware()` before constructing the runtime, then pass a bound UDP socket to `BindFD`. On success, the runtime manages the socket. [UDP setup](docs/transports.md#addressed-datagrams) · [Packet exchange](examples/README.md#observe-packet-boundaries)

### Reading a file

Suppose you are scanning a file and occasionally need to look ahead. With `Backend`, you can read at a specific offset without moving the file position used by the scan.

Start at the beginning of a file containing `abcdefghijklmnop`. Submit one `ReadOp` at a time with a four-byte buffer. An `Offset` of `-1` reads from the current position and advances it. Other valid offsets count bytes from zero at the start of the file. In the third read, look ahead to `m` at offset `12`. The next ordinary read still starts at `i`.

| `Offset` | Bytes read | Next position for the scan |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

Keep the token returned by a successful `Backend.Submit`. Pass a nonempty slice to `Backend.Poll(completions)`. An idle poll returns `(0, nil)`. For `(n, nil)`, look for the matching `Completion.Token` in `completions[:n]`.

Keep the file open and leave the buffer untouched until the read completes. Check the completion’s `Err` before using `Value.Res` as the number of bytes read. [File examples](operation_test.go) · [Resource lifetimes](agents/INDEX.md)

## A reply after input EOF

The line server uses a newline to mark the end of each request. The [guarded TCP server](examples/guarded-runtime/README.md#follow-one-reply) expects exactly two bytes followed by the end of input (EOF). The client sends the bytes `07 35` (shown in hexadecimal), closes only its write side and keeps reading. `ByteStream` reports the bytes and EOF separately, so the server can check the length before it flips the bits of the second byte and replies with `07 ca`.

Now use those same two bytes to identify a sensor. For the key `07 35`, we want the server to return a reading of 42. We also need to tell a reading of zero from an unknown sensor. The reply uses one byte for the status and one for the reading.

### Run the lookup service

1. Inside `echo`, create a folder called `lookup`. Copy the guarded server’s [`main.go`](examples/guarded-runtime/main.go) and [`reply.go`](examples/guarded-runtime/reply.go) into it. Leave the echo server’s own `main.go` in place.
2. In `lookup/reply.go`, find `prepareReply`. Replace the entire assignment from `worker :=` through the anonymous function’s closing `})` with [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess).
3. Append the following code at the end of `lookup/reply.go`, outside the existing functions. The map holds two readings. When `ok` is true, the first reply byte becomes zero and the second carries the value.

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

Stop the previous server with Ctrl+C. From `echo`, launch the lookup service in the server terminal.

```sh
go run ./lookup -listen 127.0.0.1:9000
```

Run this command in the client terminal. `printf` reads the octal escapes `\007` and `\065` and sends two bytes, `07 35` in hexadecimal. OpenBSD netcat’s `-N` closes the write side so the server knows the key is complete. `od` displays the reply in hexadecimal. [OpenBSD netcat manual](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

You should see `00 2a`. The first byte, `00`, means the key exists. The second, `2a`, is 42 in hexadecimal.

The server exits after one query. For each row below, start it again and change only the second octal escape (`\065`) in the client command. Each run uses a new connection.

| Second escape | Key | Reply | Meaning |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | The reading is 42 (hex `2a`). |
| `\066` | `07 36` | `00 00` | The reading is zero. |
| `\067` | `07 37` | `01 00` | The key is missing. |

### How a reading reaches the client

You’ve made all the changes the service needs. The next three snippets trace `07 35` through the code you already have, from the first byte to the reply `00 2a`.

#### Recognize the complete key

A read can end after the first byte. Even after two bytes, the server needs to know whether a third will follow. `OnData` reports incoming bytes and `OnEnd` reports the end of input. In [`reply.go`](examples/guarded-runtime/reply.go), [`tempo.Both`](https://code.hybscloud.com/tempo) passes each event to two observers. One remembers the key and the other remembers whether the client has finished writing. You can replay a request in two pieces like this.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

Each `Step` returns the next state. `h.Observe()` gives you both observations together. `input.Left` in the next example holds the key and its length. `input.Right` tells you whether input has ended.

| Event | Key so far | Input ended | Next action |
|---|---|---|---|
| First read | `07` | No | Wait for the second byte. |
| Second read | `07 35` | No | Wait for EOF to confirm the length. |
| Input EOF | `07 35` | Yes | Look up the reading. |

Reading `07 35` in a single callback gives the same observation as reading the bytes separately. The server keeps only the key, its length and the EOF flag. The runtime can release each input chunk as soon as `OnData` returns.

#### Prepare the reply once

Inside `wireReply.prepareReply`, `front` and `worker` are two parts of the same Go program. They use [sess](https://code.hybscloud.com/sess) to exchange values locally. `front` sends the key and waits for a reply. `worker` receives the key, calls `lookup` and sends the result back.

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

[`sess.RunExpr`](https://code.hybscloud.com/sess) runs that exchange and stores `00 2a` in `r.body`. The client is still waiting. [`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) describes the write to the socket, and [`takt.Step`](https://code.hybscloud.com/takt) pauses just before it. The server saves that step as `pending`.

In the uppercase example, you resumed the send with a byte count. Here the pending write has type [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont). It resumes with a receipt when the runtime accepts the reply.

#### Check permission on each attempt

The reading is fixed, but the client’s permission can change. Each time the [event loop](examples/guarded-runtime/main.go) calls `replyWriter.offer`, `policy.Local` reads the current permission. If the client still has access, [`cove.CheckSuspensionExpr`](https://code.hybscloud.com/cove) pairs that permission with the pending write in `view`. The writer immediately passes `view` to [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) on the same goroutine.

```go
grant, live := policy.Local(w.endpoint)
if !live {
	return nil, pending, urex.ErrClosed
}
view, allowed := cove.CheckSuspensionExpr(*grant, pending, cove.ExprAtom(func(g bool) bool { return g }))
if !allowed {
	return nil, pending, nil
}
receipt, next, err := takt.AdvanceSuspension(w, view)
return receipt, next.Suspension, err
```

The writer calls `ByteStream.Borrow`, copies the reply into the buffer, seals it with `Commit` and passes the record to `TrySend`. On acceptance, [takt](https://code.hybscloud.com/takt) resumes the computation with the receipt. The server calls `receipt.Observe()` as it polls to track the outcome and byte count.

If the only output buffer is busy, `Borrow` returns [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox). The server keeps `pending` and checks permission again on the next attempt. If the check succeeds, it gets a fresh `view` of the same write without repeating the lookup.

Suppose the reading rises from 42 to 43 during the wait. With permission, the client receives `00 2a`, the original value of 42. If permission was revoked before the retry, the server discards the pending write and the client sees EOF without a reply. [Permission changes and retries](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### Check the same write twice

You can try both permission decisions without starting the server. Create `lookup/lookup_test.go` alongside `reply.go`. Use `package main` and import `"fmt"`, [`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) and [`"code.hybscloud.com/cove"`](https://code.hybscloud.com/cove). Put this code inside `func Example()`.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07, 0x35})
h = h.Step(inputEvent{end: true})

var r wireReply
pending := r.prepareReply(h)
defer pending.Discard()

allow := cove.ExprAtom(func(grant bool) bool { return grant })
for _, grant := range []bool{true, false} {
	_, ok := cove.CheckSuspensionExpr(grant, pending, allow)
	fmt.Printf("% x %t\n", r.body, ok)
}
// Output:
// 00 2a true
// 00 2a false
```

From `echo`, run `go test -run '^Example$' ./lookup`. The first check allows the write and the second denies it. Both see `00 2a`. Checking permission leaves the write pending, so the example can check twice and discard it once. In the server, a successful `TrySend` hands the record to the runtime. A later permission change cannot recall that write.

## Assigning players to rooms

The [room service](examples/match/README.md) shows how to build an application on these APIs. A player asks for a seat in a pool of rooms. [`dispatch`](dispatch/example_test.go) maps a request code or path to an action. [`lobby`](lobby) chooses a room and records the assignment.

Use [`lobby.NewWithPolicy`](lobby/example_test.go) to choose how to fill rooms. For example, you can favor the least occupied open room.

Joining a room can change which players see one another, even when nobody moves. [`interest`](interest/examples/scene/README.md) computes the view for each player. [Follow a request through two TCP loops](examples/lobbytcp/README.md) · [Compare the players’ views](examples/testdata/roomview/README.md)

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

Suppose request 1 uses code `0x2101` and the server returns `PoolFull`. The reply gets lost and a seat opens up. The client can retry request 1 under the equivalent path `/match/fill`. If the player is still authorized, the same session gets the original `PoolFull` decision. A new request with sequence 2 can take the seat. [Request identity](examples/match/README.md#retry-under-another-name)

## Buffers and retries

The input slice passed to `HandleData` is valid for the duration of the callback. For nonempty TCP writes, `Runtime.Send` copies the bytes it accepts, so you can reuse your own send buffer as soon as the call returns.

Use `HandleWritten` to count the bytes written locally. If you need confirmation from the peer, have it acknowledge each message after processing it.

The `ErrWouldBlock` signal from [iox](https://code.hybscloud.com/iox) means that an operation has to wait. To decide who should retry, check whether the call already accepted the bytes.

| Call | Result | What to do next |
|---|---|---|
| `Runtime.Send` | `nil` | The runtime queued the write or submitted it to the kernel. Track completion in `HandleWritten`. |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | The runtime accepted the bytes. Let `Poll` retry submission while the connection stays open. Resending can duplicate the write. |
| `Runtime.Send` | `ErrSendQueueFull` | The runtime refused the write before copying. If the data fits within `MaxPendingSendBytes`, retry after `HandleWritten` on this connection and check the result. Split larger payloads. |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | You have no draft yet. Keep the data and retry the borrow when capacity is available. |

The built-in echo handler reports `ErrSendQueueFull` to `HandleError` and drops that chunk. To retry in your own handler, save a bounded copy before returning from `HandleData`.

`ByteStream` and `Framed` use records for output. Call `Borrow` for a writable buffer, fill it and call `Commit` to seal a `Record`. If `TrySend` fails, you still own the record. Retry it when appropriate or release it with `Record.Return`.

When `TrySend` succeeds, the runtime takes ownership of the record and returns a `Receipt`. Call `Observe` as you poll. Once both `Done` and `Released` are true, check the final result (`Err`) and payload byte count (`Written`). Call `Receipt.Return` even if the write failed. [Send receipts](docs/native.md#output) · [Retry a write](agents/skills/retry-a-write.md)

## Platform support

Supported architectures are amd64, arm64, riscv64 and loong64. The default arm64 build requires FEAT_LSE2. For production builds and benchmarks, use the Go compiler with `atomix` intrinsics to inline atomic operations. [Compiler releases](https://github.com/hayabusa-cloud/go/releases)

Each ring registers 64 MiB of buffers by default. Set the locked-memory limit (`RLIMIT_MEMLOCK`) high enough to cover the buffers and kernel queues for all rings running under the same account. [Sizing examples and benchmarks](docs/performance.md#locked-memory)

Inspired by [sox](https://code.hybscloud.com/sox).

## License

[MIT License](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
