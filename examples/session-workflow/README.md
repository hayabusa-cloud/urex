# Echo a value between session peers

A `SessionHandler` connects two local [sess](https://code.hybscloud.com/sess) endpoints. On accept, the handler runs `EchoProtocol` on one endpoint and gives the application the other as `peer`. The [setup example](main.go) constructs the handler. The test below drives a complete exchange without opening a socket.

Run the [example](../../example_test.go) from the repository root.

```sh
go test -timeout 120s -v -run '^ExampleSessionHandler$' .
```

1. The application sends `hello` through `peer` once. Its first receive returns [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), so the example prints `waiting for echo`.
2. The example calls `HandleData` with `socket input`. That callback gives `EchoProtocol` a turn to process the queued value.
3. The application retries the pending receive with [`sess.Advance`](https://code.hybscloud.com/sess) and gets `hello`. The echoed value came from the local peer.

To send the result to a TCP client, the connection owner must write it to the socket. The guarded server runs a local session to transform a request, then sends the resulting two bytes through `ByteStream`. [From a local session to a TCP reply](../guarded-runtime/README.md)
