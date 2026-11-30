# client-dual protocol

Server:

```text
recv request
send reply
close
```

Client:

```text
send request
recv reply
close
```

The server and client have opposite send/receive order and the same terminal close boundary.
