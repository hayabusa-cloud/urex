# Echo one chunk, then close

This handler echoes one TCP chunk and then closes the connection. Closing is the last operation in the program, so a partial socket write can finish before the handler closes the descriptor. Use this as the body of the per-connection function passed to `NewEffHandler`.

```go
return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
	return urex.SendThen(conn, data, urex.PerformClose(conn))
})
```

`RecvBind` supplies the received bytes. On a successful exchange, `SendThen` waits for its own local write to finish before `PerformClose` runs. With this handler installed in the TCP server, send a short request and keep the client open. The server sends back the first chunk it read, then the client sees EOF. [Handler construction](main.go) · [Complete TCP server](../echo/README.md#run-the-server)

A TCP read can end partway through a message. If the exchange should echo one whole line before closing, put line framing ahead of the handler. [Newline-delimited input](../framed-stream/README.md)
