# Compose handlers with middleware

A TCP read can split a line or deliver several at once. A line decoder collects the bytes until it finds a newline. The handler behind it, called `next` here, then receives one `HandleData` call per complete line.

```go
handler := urex.Apply(next, urex.MessageBoundaryMiddleware(urex.LineBoundary()))
```

Given `"he"` followed by `"llo\n"`, `next` receives `"hello\n"` once. It may use the slice until the callback returns. `Apply` takes the destination first, then the wrappers in the order events reach them. `Chain` lets you choose the destination later.

## Count and echo lines

Start with the [TCP echo program](../../examples/echo/README.md#run-the-server). Add `"fmt"` to the imports in `main.go` and replace the body of `serve` with the code below. The counter and the echo handler share a `ServeMux`. Each time `splitLines` delivers a complete line, the mux calls the counter first and the echo handler second.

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

Run `go run .` in the server terminal and `nc 127.0.0.1 9000` in the client terminal. Send `hello`, a blank line and `bye`, pressing Enter after each. A blank line contains one newline, so it counts too.

Once all three echoes arrive, press Ctrl+C in the server terminal. `ListenAndServe` returns and the next line of Go code prints `lines=3`. If the client is still waiting for input, press Ctrl+C in its terminal too.

To count only nonblank lines, put the filter after the decoder. [Filtering lines](../../examples/middleware-chain/README.md#filter-after-finding-the-line)

## Give a handler its own state

To reuse the counter in other servers, give it a `HandleData` method. Add this type and method to `main.go` outside `serve`.

```go
type lineCounter struct{ lines int }

func (c *lineCounter) HandleData(context.Context, urex.Conn, []byte) {
	c.lines++
}
```

In `serve`, make three changes.

1. Replace `var lines int` with `counter := new(lineCounter)`.
2. Replace the `mux.OnData` call with `mux.HandleAny(counter)` or `mux.OnData(counter.HandleData)`. Keep it before `mux.Handle(echo)`.
3. Pass `counter.lines` to `fmt.Printf` in place of `lines`.

Try the same three lines again. The output is still `lines=3`. The count now belongs to a value that you can pass to other code. Embed `urex.NoopHandler` if the type also needs to satisfy the full `Handler` interface. [Handler interfaces](../../handler.go) · [Mux registration](../../serve_mux.go)

## Matching the wire format

For the payload `A`, the wire format determines which bytes reach the handler. Both byte columns are hexadecimal.

| Decoder | On the wire | Passed to `HandleData` |
|---|---|---|
| `MessageBoundaryMiddleware(LineBoundary())` | `41 0a` | `41 0a` |
| `MessageBoundaryMiddleware(LengthPrefixedBoundary())` | `00 00 00 05 41` | `00 00 00 05 41` |
| `FramerMiddleware()` | `01 41` | `41` |

`LengthPrefixedBoundary` reads a four-byte big-endian length that includes the header. Both boundary decoders preserve the framing, so echoing the callback bytes reproduces the original wire message.

The default `FramerMiddleware` reads `framer.BinaryStream` and removes its variable-width payload-length prefix. `Runtime.Send` writes exactly the bytes supplied. To reply to a `Framed` peer from a raw handler, use `framer.EncodeHeader` and send the header and payload together. An empty reply is the single byte `0x00`. [Framed TCP peers](../../examples/native-framed/README.md)

## Sizing a line buffer

`WithMessageBoundaryBufferLimit` bounds the saved suffix plus the entire incoming chunk. The decoder checks that sum before searching for a newline. [Nested input](safety.md#buffer-lifetime) shares this limit. Exceeding the limit closes a runtime-bound connection.

For sequential reads, if a valid line is at most *L* bytes including its newline and a read delivers at most *B* bytes, `(L - 1) + B` accepts every split of valid input. Up to `L - 1` bytes may already be waiting. Enforce the maximum line length separately.

For eight-byte lines and four-byte reads, the limit is eleven. A saved `1234567` followed by `\n\n\n\n` must fit before even the first line can be delivered. A limit of ten would accept those same lines if their newlines arrived separately.

## More middleware

[Constructor catalog](catalog.md) · [Wrapper order and runtime binding](patterns.md) · [Buffer and connection lifetimes](safety.md) · [Two-chunk decoder example](../../examples/framed-stream/README.md)
