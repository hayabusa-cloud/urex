# Compose handlers with middleware

A TCP read can split a line or deliver several at once. Wrap a handler with a line decoder to give it one complete line per `HandleData` call.

```go
handler := urex.Apply(next, urex.MessageBoundaryMiddleware(urex.LineBoundary()))
```

Given `"he"` followed by `"llo\n"`, `next` receives `"hello\n"` once. It may use the slice until the callback returns. `Apply` takes the destination first, then the wrappers in the order events reach them. `Chain` lets you choose the destination later.

## Count and echo lines

Add `"fmt"` to the TCP server’s imports and replace its `serve` function with this one. The mux calls the counter first, then passes the same line to the echo handler. [TCP server and setup](../../examples/echo/README.md#run-the-server)

```go
func serve(ctx context.Context) error {
	echo := urex.NewEchoHandler(nil)
	var lines int
	mux := new(urex.ServeMux)
	mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
	mux.Handle(echo)
	handler := urex.Apply(mux, urex.MessageBoundaryMiddleware(urex.LineBoundary()))

	err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
	fmt.Printf("lines=%d\n", lines)
	return err
}
```

Start the server with `go run .` and connect with `nc 127.0.0.1 9000`. Send `hello`, a blank line, and `bye`, pressing Enter after each. Once all three echoes arrive, stop the server with Ctrl+C. It prints `lines=3`. To count only nonblank lines, put the filter after the decoder. [Filtering lines](../../examples/middleware-chain/README.md#filter-after-finding-the-line)

## Give a handler its own state

A reusable counter needs only the `DataHandler` method. Register the value with `mux.HandleAny(counter)` or the method with `mux.OnData(counter.HandleData)`.

```go
type lineCounter struct{ lines int }

func (c *lineCounter) HandleData(context.Context, urex.Conn, []byte) {
	c.lines++
}
```

Replace the inline counter with `counter := new(lineCounter)` and register it before the echo handler. Read `counter.lines` after the loop returns. Embed `urex.NoopHandler` if the type also needs to satisfy the full `Handler` interface. [Handler interfaces](../../handler.go) · [Mux registration](../../serve_mux.go)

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

`WithMessageBoundaryBufferLimit` bounds the saved suffix plus the entire incoming chunk. The decoder checks that sum before searching for a newline. Exceeding the limit closes a runtime-bound connection.

If a valid line is at most *L* bytes including its newline and a read delivers at most *B* bytes, `(L - 1) + B` accepts every split of valid input. Up to `L - 1` bytes may already be waiting. Enforce the maximum line length separately.

For eight-byte lines and four-byte reads, the limit is eleven. A saved `1234567` followed by `\n\n\n\n` must fit before even the first line can be delivered. A limit of ten would accept those same lines if their newlines arrived separately.

## More middleware

[Constructor catalog](catalog.md) · [Wrapper order and runtime binding](patterns.md) · [Buffer and connection lifetimes](safety.md) · [Two-chunk decoder example](../../examples/framed-stream/README.md)
