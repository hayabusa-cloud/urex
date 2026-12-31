# Echo bytes over TCP

This TCP server echoes each client’s input. Press Ctrl+C to stop the server and close all connections.

## Run the server

Open two terminals. In the server terminal, [create the `echo` module](../../README.md#installation). If you already have a module, add `urex` in an empty directory inside it.

```sh
go get code.hybscloud.com/urex
```

Save this server as `main.go`. The [separate program in this directory](main.go) runs without a listener.

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"

	"code.hybscloud.com/urex"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := serve(ctx); err != nil && err != context.Canceled {
		log.Fatal(err)
	}
}

func serve(ctx context.Context) error {
	echo := urex.NewEchoHandler(nil)
	return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
}
```

**Server terminal** — Run the server from the directory containing `main.go`. It waits silently for local connections on `127.0.0.1:9000`.

```sh
go run .
```

**Client terminal** — Connect with OpenBSD netcat (`nc`).

```sh
nc 127.0.0.1 9000
```

Type `hello` and press Enter. Most terminals show `hello` twice, first as input and then as the reply.

Ctrl+C in the client terminal disconnects just that client. If `nc` keeps waiting after the server stops, press Ctrl+C there too.

## Change what the server does

Keep `main` and the signature of `serve`. For each variation, update the imports, replace the body of `serve` and restart the server.

- [Count and echo lines](../../docs/middleware/README.md#count-and-echo-lines) to see how a single read can contain more than one message.
- [Reply in uppercase](../request-reply/README.md) to handle a series of requests on one connection.
- [Echo one chunk, then close](../effect-protocol/README.md) to see how the client learns the exchange has ended.

## When a client finishes writing

The plain TCP handler starts closing the connection when it reads EOF. To send a reply after the client finishes writing, use a transport that reports the end of input separately. `ByteStream` lets you keep your wire format, and `Framed` uses length-prefixed messages. [Reply after peer EOF](../guarded-runtime/README.md) · [Framed peers](../native-framed/README.md)

The built-in handler attempts one send per input chunk. If the queue is full, the runtime reports `ErrSendQueueFull` to `HandleError`. This echo server leaves that method empty, so it drops the chunk. To retry in your own handler, keep a bounded copy before returning. [Buffers and retries](../../README.md#buffers-and-retries)

## Let a context stop an idle runtime

The [program in this directory](main.go) uses `NewRuntime` to bind the echo handler. `Run` drives the idle loop until its one-millisecond context expires. Run it from the repository root. A clean timeout produces no output.

```sh
go run ./examples/echo
```

If you embed the server in a longer-lived process, `ListenAndServe` can return a `*urex.ShutdownError` when the runtime still owns resources. Use `errors.As` to recover that error and retry `Shutdown` on its `Runtime` from the same goroutine once the outstanding work can settle. [Drive and shut down a runtime](../discard/README.md)
