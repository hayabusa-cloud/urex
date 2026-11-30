# Reply to each line in uppercase

Keep one TCP connection open and send `hello` and `bye` on separate lines. This server replies with `HELLO` and `BYE`, even if both requests arrive in the same read. The middleware finds the lines and the effect handler sequences their replies.

Start with the echo program, add the imports `"bytes"` and `"code.hybscloud.com/kont"`, and replace its `serve` function with this one. [Complete echo program](../echo/README.md#run-the-server)

```go
func serve(ctx context.Context) error {
	upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
		return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
	})
	handler := urex.Apply(upper, urex.MessageBoundaryMiddleware(urex.LineBoundary()))
	return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
}
```

Start the server with `go run .` and connect with `nc 127.0.0.1 9000` in another terminal. A blank line also gets a reply because its newline is part of the input. Your own processor can return a nonempty byte slice to send or `nil` to close the connection. The repository example shows the same processor acting directly on TCP chunks. [Chunk processor](main.go) · [Line framing](../framed-stream/README.md)

If another line arrives while the first reply is pending, `EffHandler` queues a copy for the next receive. Two limits govern different bytes here. The line decoder buffers input while looking for delimiters. Once a complete line reaches the effect handler, `WithEffPendingDataLimit` bounds the bytes it can keep waiting on that connection. Exceeding the latter reports `ErrEffPendingDataFull` and closes the connection. [Sizing the line buffer](../../docs/middleware/README.md#sizing-a-line-buffer)
