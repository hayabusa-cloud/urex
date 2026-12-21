# Echo one chunk, then close

This server echoes the first group of bytes it reads from each client and then closes that connection. The server keeps listening for new clients.

Start with the [TCP echo program](../echo/README.md#run-the-server). In `main.go`, import [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) and replace the body of `serve`.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

Start the server with `go run .`. In a second terminal, use OpenBSD netcat to send one byte.

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` sends a single byte, `x`, without a newline. The server echoes it and closes the connection. When the reply ends, `wc -c` prints the number of bytes it received, `1`. Run the command again to see that the server still accepts new connections. Press Ctrl+C in the server terminal when you finish.

`RecvBind` passes the incoming bytes to the function. `SendThen` waits for the local write to finish before `PerformClose` runs, even if the socket writes only part of the data at first. [Handler construction](main.go)

A TCP read can end partway through a message. If the exchange should echo one whole line before closing, put line framing ahead of the handler. [Newline-delimited input](../framed-stream/README.md)
