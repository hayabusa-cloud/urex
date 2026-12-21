# One request, two protocols

The [client](client.go) and [server](server.go) each describe one exchange. Read down either column to follow one side of the connection.

| Step | Client | Server |
|---|---|---|
| Request | `SendThen` sends `ping`. | `RecvBind` receives the first chunk. |
| Reply | `RecvBind` waits for the first reply chunk. | `SendThen` sends `reply:` followed by the bytes it received. |
| Close | `PerformClose` runs after that receive. | `PerformClose` runs after the local write completes. |

Each send corresponds to a receive on the other side. TCP can split either byte sequence across reads. To wait for a complete line, [decode the input before running the protocol](../request-reply/README.md).
