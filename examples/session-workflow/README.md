# Echo a value between session peers

Each accepted TCP connection gets a pair of local `sess` endpoints. The session handler drives `EchoProtocol` on one. Application code can use the other, passed to the factory as `peer`, to send a byte slice and receive it back.

```go
handler := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
	return urex.EchoProtocol()
})
```

This factory constructs the echo term. Receive and write callbacks advance it, while the Go values travel between the two local session endpoints. To follow `hello` from a peer through the echo term and back, run the round-trip test from the repository root. [Handler source](main.go) · [Round-trip test](../../protocol_test.go)

```sh
go test -v -run '^TestEchoProtocolRoundTrip$' .
```

To send the result to a TCP client, the connection owner must write it to the socket. The guarded server runs a local session to transform a request, then sends the resulting two bytes through `ByteStream`. [From a local session to a TCP reply](../guarded-runtime/README.md)
