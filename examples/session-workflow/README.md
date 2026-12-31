# Wake a local session

On accept, a `SessionHandler` creates two local [sess](https://code.hybscloud.com/sess) endpoints. The handler runs a role on one and gives the application the other as `peer`. The owner can call `WakeSession(ctx, conn, peer)` after recording a reading or sending a message. Both examples run without a socket.

## Wait for a reading

Run the [sensor example](main.go) from the repository root.

```sh
go run ./examples/session-workflow
```

It prints `21`, the first reading seen twice in a row. The owner records every reading and wakes the role once per batch.

| Readings | What the role does | What the peer sees |
|---|---|---|
| `20, 21` | `AwaitObservation` gets `cove.Hold` and stays pending. | `iox.ErrWouldBlock`. Keep the pending receive. |
| `21, 22, 22` | The new `21` matches the previous batch’s last reading. The check returns `cove.Permit` and the role sends `21`. | Retrying the same receive returns `21`. |

One wake per batch works because the [history](main.go) keeps the first match and permission stays valid. If the answer or permission can change again, wake the role at each change that matters. [Batch boundary tests](main_test.go)

## Wait for a peer

Run the [echo example](../../example_test.go) from the repository root.

```sh
go test -timeout 120s -v -run '^ExampleSessionHandler$' .
```

The peer sends `hello` once. The first receive returns [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), so the example prints `waiting for echo`. The owner calls `WakeSession` with the original peer to let `EchoProtocol` process the request. Retrying the receive with `sess.Advance` yields `hello`.

To send a session result to a TCP client, the connection owner must write it to the socket. The [guarded server](../guarded-runtime/README.md) does this with `ByteStream`.
