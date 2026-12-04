# Echo bytes over TCP

This is a complete TCP echo server. When a client sends bytes, the handler writes them back on the same connection. The context passed to `ListenAndServe` lets the main function stop the listener and its connections together.

## Run the server

Add `urex` to your Go module. [Build requirements](../../README.md#installation)

```sh
go get code.hybscloud.com/urex
```

Save the server as `main.go`.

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

Start the server from the directory containing `main.go`.

```sh
go run .
```

In a second terminal, connect with netcat.

```sh
nc 127.0.0.1 9000
```

Type `hello` and press Enter. Keep the client open until the server echoes the line. You can send more lines on the same connection. Ctrl+C in the client terminal disconnects that client. Ctrl+C in the server terminal stops the server.

The plain TCP handler starts closing the connection when it reads EOF. To send a reply after the client finishes writing, use a transport that reports the end of input separately. `ByteStream` lets you keep your wire format, and `Framed` uses length-prefixed messages. [Reply after peer EOF](../guarded-runtime/README.md) · [Framed peers](../native-framed/README.md)

The built-in handler attempts one send per input chunk. If the queue is full, the runtime reports `ErrSendQueueFull` to `HandleError`. This echo server leaves that method empty, so it drops the chunk. To retry in your own handler, keep a bounded copy before returning. [Buffers and retries](../../README.md#buffers-and-retries)

## Let a context stop an idle runtime

The repository also includes a smaller example of the lifecycle alone. `NewRuntime` binds the same handler, and `Run` drives an idle loop until its one-millisecond context expires. The command exits silently on a clean deadline and reports any shutdown error. Run it from the repository root. [Example source](main.go)

```sh
go run ./examples/echo
```

If you embed the server in a longer-lived process, `ListenAndServe` can return a `*urex.ShutdownError` when the runtime still owns resources. Use `errors.As` to recover that error and retry `Shutdown` on its `Runtime` from the same goroutine once the outstanding work can settle. [Drive and shut down a runtime](../discard/README.md)
