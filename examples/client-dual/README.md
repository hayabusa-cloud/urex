# Read the client and server side by side

The client sends `ping` and waits for input. The server waits for input and sends back the first chunk with the prefix `reply:`. The client closes after its first read, and the server closes after its write completes locally. [Client](client.go) · [Server](server.go)

If the server reads all four bytes at once, it sends `reply:ping`. If its first read delivers only `pi`, it sends `reply:pi`. The client also consumes just its first input chunk. To make a reply depend on a whole request, choose a boundary both peers recognize. [Line-oriented request and reply](../request-reply/README.md)

Run the construction test for both protocols from the repository root.

```sh
go test -v -run '^TestClientDualExampleConstructsProtocols$' ./examples/client-dual
```

The test builds both protocols without opening sockets. [Compare the operations](protocol.md) or [run two TCP peers](../native-framed/README.md) that preserve message boundaries across reads.
