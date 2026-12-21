# Reply to each line in uppercase

Send `hello` and `bye` on separate lines over one TCP connection. The server replies with `HELLO` and `BYE` in order, even if both requests arrive in the same read. The middleware finds the lines and the protocol handles one exchange at a time.

Start with the [TCP echo program](../echo/README.md#run-the-server). In `main.go`, add `"bytes"` and [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) to the imports. Remove `"fmt"` if you added it for the line counter. Keep `main` and replace the body of `serve`.

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

Start the server with `go run .` and connect with `nc 127.0.0.1 9000` in another terminal. Press Enter after each line and wait for the reply.

| Type in the client | Reply from the server |
|---|---|
| `hello` | `HELLO` |
| Just press Enter | A blank line |
| `bye` | `BYE` |

`bye` is an ordinary request. You can keep sending lines. Press Ctrl+C in each terminal when you finish. To change the reply, replace `bytes.ToUpper` with a function that returns a nonempty byte slice to send or `nil` to close the connection.

`splitLines` collects bytes until it finds a newline, including that newline in the request. `EffRequestReplyProtocol` receives one line, sends its uppercase form and waits for the local write to finish before asking for another line.

If a second complete line arrives while the first reply is pending, `EffHandler` saves a copy for the next receive. The [line buffer](../../docs/middleware/README.md#sizing-a-line-buffer) holds an unfinished line. `WithEffPendingDataLimit` bounds the total bytes queued for the protocol on that connection. Exceeding this limit reports `ErrEffPendingDataFull` and closes the connection.

To inspect the operations directly, [step through the protocol without a socket](../../README.md#try-the-protocol-without-a-socket). The [program in this directory](main.go) constructs the handler without a listener or [line decoder](../framed-stream/README.md). Mounted as written, it processes each TCP chunk separately.
