# Deliver one line per callback

Suppose TCP delivers `"alpha\nbe"` in one read and `"ta\n"` in the next. A line-oriented handler should receive `"alpha\n"` and `"beta\n"`. Wrap the handler with a newline decoder to get that behavior.

```go
return urex.Apply(next, urex.MessageBoundaryMiddleware(urex.LineBoundary()))
```

The decoder saves `"be"` until the next read completes the line. It includes the delimiter in the borrowed slice passed to `HandleData`, so a blank line arrives as `"\n"`. If the peer ends its input with `"tail"` and no newline, the connection closes without delivering `"tail"`. A protocol that uses EOF itself to finish a request can handle that event explicitly with `ByteStream`. [Reply after peer EOF](../guarded-runtime/README.md)

From the repository root, run the test that supplies the two chunks above and checks the resulting callbacks.

```sh
go test -v -run '^TestFramedStreamExampleEmitsLinesAcrossChunks$' ./examples/framed-stream
```

[Example source](main.go) · [Test](main_test.go) · [Sizing the line buffer](../../docs/middleware/README.md#sizing-a-line-buffer) · [A line-oriented server](../request-reply/README.md)
