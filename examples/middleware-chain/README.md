# Filter a data event before forwarding it

This filter forwards a data event only when its slice contains bytes. Other events continue to the next handler. `DataMiddleware` supplies that handler as `next`, so the filter can decide whether to call it.

```go
nonEmpty := urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
	return func(ctx context.Context, conn urex.Conn, data []byte) {
		if len(data) > 0 {
			next.HandleData(ctx, conn, data)
		}
	}
})
```

In the example, `urex.Chain(nonEmpty, urex.MiddlewareIdentity)(urex.DiscardHandler{})` runs the filter first. An empty event stops there. A nonempty one passes through to the destination. If you put the filter after `LineBoundary`, a blank line passes too because it contains the newline byte. A filter for blank lines can inspect that delimiter after framing. [Complete chain](main.go) · [Ordering middleware](../../docs/middleware/README.md) · [TCP server](../../README.md#a-tcp-echo-server)

## Filter after finding the line

Suppose the service should count and echo only nonblank lines. In the counting server, replace the line that constructs `handler` with the following. [Counting server](../../docs/middleware/README.md#count-and-echo-lines)

```go
skipBlank := urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
	return func(ctx context.Context, conn urex.Conn, line []byte) {
		if len(line) == 1 && line[0] == '\n' {
			return
		}
		next.HandleData(ctx, conn, line)
	}
})
decode := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(mux, decode, skipBlank)
```

With input chunks `"ab"`, `"\n"`, `"\n"`, and `"c\n"`, the decoder produces three lines. The filter forwards `"ab\n"` and `"c\n"` to the mux, so the counter records two lines and the peer receives both. If you reverse the wrappers, the filter drops both isolated newlines before the decoder sees them. The mux then receives a single line, `"abc\n"`. The order changes the protocol the peer observes.
