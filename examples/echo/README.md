# Echo bytes over TCP

This TCP server sends each client its own bytes back. The context passed to `ListenAndServe` lets you stop the listener and all its connections with Ctrl+C.

## Run the server

Open two terminals on the same machine. In the first, follow the [setup instructions](../../README.md#installation) to create an `echo` module. If you already have a module, choose an empty directory inside it and add `urex`.

```sh
go get code.hybscloud.com/urex
```

Save the entire block below as `main.go`. The separate [program in this repository](main.go) shows how to stop an idle runtime. Use the code below to start a server that accepts connections.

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

**Server terminal** — From the directory containing `main.go`, start the server. It waits silently for clients. The address `127.0.0.1` keeps the example on this machine, and `9000` is the port the client will use.

```sh
go run .
```

**Client terminal** — Use OpenBSD netcat (`nc`) as your TCP client. It sends what you type to the server and displays the reply.

```sh
nc 127.0.0.1 9000
```

Type `hello` and press Enter. A typical terminal shows the line twice, once as you type it and once when the server sends it back. Try another line on the same connection.

Ctrl+C in the client terminal disconnects that client. Ctrl+C in the server terminal stops the server and closes all its connections. If `nc` keeps waiting for input after the server stops, press Ctrl+C in that client terminal to return to the prompt.

## Change what the server does

For each variation, start with the file above. Keep `main` and the signature of `serve`. Change the imports as directed and replace the code between the braces of `serve`. Restart the server and follow the client instructions for that example.

- [Count and echo lines](../../docs/middleware/README.md#count-and-echo-lines) to see how a single read can contain more than one message.
- [Reply in uppercase](../request-reply/README.md) to handle a series of requests on one connection.
- [Echo one chunk, then close](../effect-protocol/README.md) to see how the client learns the exchange has ended.

## When a client finishes writing

The plain TCP handler starts closing the connection when it reads EOF. To send a reply after the client finishes writing, use a transport that reports the end of input separately. `ByteStream` lets you keep your wire format, and `Framed` uses length-prefixed messages. [Reply after peer EOF](../guarded-runtime/README.md) · [Framed peers](../native-framed/README.md)

The built-in handler attempts one send per input chunk. If the queue is full, the runtime reports `ErrSendQueueFull` to `HandleError`. This echo server leaves that method empty, so it drops the chunk. To retry in your own handler, keep a bounded copy before returning. [Buffers and retries](../../README.md#buffers-and-retries)

## Let a context stop an idle runtime

The [program in this directory](main.go) demonstrates the runtime lifecycle without opening a listener. `NewRuntime` binds the echo handler, then `Run` drives the idle loop until its one-millisecond context expires. Run it from the repository root. It exits silently on a clean timeout and reports any shutdown error.

```sh
go run ./examples/echo
```

If you embed the server in a longer-lived process, `ListenAndServe` can return a `*urex.ShutdownError` when the runtime still owns resources. Use `errors.As` to recover that error and retry `Shutdown` on its `Runtime` from the same goroutine once the outstanding work can settle. [Drive and shut down a runtime](../discard/README.md)
