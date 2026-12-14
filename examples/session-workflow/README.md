# Echo a value between session peers

The [setup example](main.go) only constructs the handler. On each accept, the handler runs `EchoProtocol` on one local `sess` endpoint and passes the other to the factory as `peer`.

Run the [complete exchange](../../example_test.go) from the repository root.

```sh
go test -timeout 120s -v -run '^ExampleSessionHandler$' .
```

The example keeps the peer and sends `hello` once. The first receive returns `iox.ErrWouldBlock`, so the example prints `waiting for echo`. A data callback carrying `socket input` lets the handler run. Retrying the same receive yields `hello`, the value sent through the peer.

To send the result to a TCP client, the connection owner must write it to the socket. The guarded server runs a local session to transform a request, then sends the resulting two bytes through `ByteStream`. [From a local session to a TCP reply](../guarded-runtime/README.md)
