# Read the client and server side by side

The client sends `ping` and waits for input. The server waits for input and sends back the first chunk with the prefix `reply:`. The client closes after its first read, and the server closes after its write completes locally. [Client](client.go) · [Server](server.go)

If the server reads all four bytes at once, it sends `reply:ping`. If its first read delivers only `pi`, it sends `reply:pi`. The client also consumes just its first input chunk. To make a reply depend on a whole request, choose a boundary both peers recognize. [Line-oriented request and reply](../request-reply/README.md)

From the repository root, run the construction test for both protocol terms.

```sh
go test -v -run '^TestClientDualExampleConstructsProtocols$' ./examples/client-dual
```

The test constructs the two terms. To run two socket peers that preserve whole messages across TCP reads, use the framed example. [Protocol outline](protocol.md) · [Framed TCP exchange](../native-framed/README.md)
