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

Suppose the service should count and echo only nonblank lines. Start with the [counting server](../../docs/middleware/README.md#count-and-echo-lines). Keep `splitLines` and replace only the `handler :=` line with this code. The filter runs after the decoder, so an empty line consists of exactly one newline.

```go
skipBlank := urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
	return func(ctx context.Context, conn urex.Conn, line []byte) {
		if len(line) == 1 && line[0] == '\n' {
			return
		}
		next.HandleData(ctx, conn, line)
	}
})
handler := urex.Apply(mux, splitLines, skipBlank)
```

Run the server again and send `ab`, a blank line and `c`. The client receives `ab` and `c`. Stop the server with Ctrl+C to see `lines=2`.

The order of the two steps matters. Imagine the input arrives in four pieces, `"ab"`, `"\n"`, `"\n"` and `"c\n"`. With `splitLines` first, the filter sees three complete lines and drops the blank one. If you reverse the steps, the filter drops both isolated newlines before the decoder sees them. The two remaining pieces then form a single line, `"abc\n"`.
