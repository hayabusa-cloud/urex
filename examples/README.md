# urex examples

Start with the TCP echo server. Send it a line and read the same bytes back. To give those bytes meaning, change one function so the server recognizes lines and replies in uppercase. To use length prefixes instead, run the framed peers and send an empty message over the wire. [Run the echo server](echo/README.md#run-the-server) · [Reply to a line](request-reply/README.md) · [Exchange framed messages](native-framed/README.md)

Run the bundled examples from the repository root on supported Linux. [Build requirements](../README.md#installation)

## Run a server or drive a loop

| Example | What you can try |
|---|---|
| [Framed TCP messages](native-framed/README.md) | Run both peers, observe message boundaries and see when one output record can be reused. |
| [A guarded TCP reply](guarded-runtime/README.md) | Send a two-byte request, half-close the connection and read the response. |
| [Automatic runtime lifecycle](echo/README.md) | Run the complete echo server. A smaller example shows how a context deadline stops an idle loop. |
| [Manual runtime lifecycle](discard/README.md) | Start the runtime, poll once and stop it from your own loop. |

## Build a handler

These examples construct handlers you can pass to `ListenAndServe`. The [TCP echo server](../README.md#a-tcp-echo-server) shows where to plug one in.

| Example | What the handler does |
|---|---|
| [Count and echo lines](../docs/middleware/README.md#count-and-echo-lines) | Use a `ServeMux` to count each decoded line and deliver it to the echo handler. Read the count when the server stops. |
| [Uppercase replies](request-reply/README.md) | Add line framing to a request/reply handler and send several requests on one connection. |
| [One exchange, then close](effect-protocol/README.md) | Express a receive, send and close in order. |
| [Newline-delimited input](framed-stream/README.md) | Deliver complete lines even when reads divide a line. |
| [Ordered middleware](middleware-chain/README.md) | Filter empty data events before another handler sees them. |
| [Local session echo](session-workflow/README.md) | Exchange Go values with a `sess` peer for a connection. |

[Follow one reply](guarded-runtime/README.md#follow-one-reply) from a two-byte TCP request to a local session exchange and a socket write. If the write has to wait, the server keeps the reply and rechecks permission before trying again.

## Admit a player to a room

A code or literal path can name an action on its own. When both name the same action, switching names preserves its state.

| Example | What to check |
|---|---|
| [Share a move allowance](../dispatch/example_test.go) | In the second example, three moves produce `-3`, `3`, then `0`. Moving right by path uses up the same allowance as moving right by code. Moving left has its own allowance. |
| [Recover a lost reply](match/README.md#retry-under-another-name) | A player switches from a code to a path on retry. The server checks permission again. If the request is still authorized, the lobby replays the original decision even after a seat opens up. |

Run the movement examples and the room tests in memory.

```sh
GOWORK=off go test -v -timeout 120s -run '^(Example|ExampleRoutes_Action|TestSingleNameReplay|TestLostReply)$' ./dispatch ./examples/match
```

[Show the room to its players](../interest/examples/scene/README.md) with Locus. Two players can stand still and become visible to each other when they join the same room. [Compare the checkpoints](testdata/roomview/README.md) for direct calls and requests from [two TCP loops](lobbytcp/README.md).

## Follow one operation through completion

| Example | What you can trace |
|---|---|
| [Timeout and cancellation](temporal-completion/README.md) | Match two independent completions and decide when the ring can stop. |
| [A bounded runner](runner/README.md) | Follow a suspended operation through resumption and the release of its kernel resources. |
| [Client and server effects](client-dual/README.md) | Compare two peers’ send, receive and close operations side by side. |
| [An owned-message workflow](workflow/README.md) | Follow a message, an output record and its receipt through a generated echo loop. |

## Observe packet boundaries

To handle UDP on a `Runtime`, mount `Datagrams.Middleware()` before constructing the runtime, then pass a bound UDP descriptor to `BindFD`. Success transfers the socket to the host. Each received packet goes to `DatagramOptions.OnPacket`, where `PacketView.Info().Peer` identifies the sender. The payload is borrowed for the callback. To keep it longer, call `Retain` inside the callback and `Return` the resulting loan when finished. [Datagram setup and ownership](../docs/transports.md#addressed-datagrams)

With an eight-byte receive limit, both `12345678` and `123456789` deliver the bytes `12345678`. Only the second packet sets `Info().Truncated`. An empty datagram still produces a callback with a sender address and zero payload bytes. A TCP `ByteStream` can complete an empty output record locally without sending any bytes. [Linux UDP receive semantics](https://man7.org/linux/man-pages/man7/udp.7.html) · [Raw stream output](../docs/transports.md#raw-streams)

Run the addressed-packet example from the repository root. It exercises IPv4 and IPv6 with a 64-byte limit. The peer sends `held`, an empty packet and an 80-byte packet. The receiver checks lengths 4, 0 and 64, verifies truncation on the last packet, and sends replies back to the original peer. [Loopback exchange](../datagram_test.go)

```sh
go test -v -timeout 120s -run '^TestDatagramsAddressedEmptyTruncatedAndRetained$' .
```
