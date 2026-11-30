# Drive the runtime one poll at a time

An application that already has an event loop can decide when to give `urex` a turn. This example starts an idle runtime, calls `Poll` once and stops it. Run it from the repository root.

```sh
go run ./examples/discard
```

Here `Poll` returns `ErrWouldBlock` because the loop is idle. A longer-lived owner can do other work or back off before polling again. This program calls `Stop` and exits silently. [Example source](main.go)

To shut down the whole runtime and inspect the result, call `Shutdown` on the goroutine that drove `Start` and `Poll`. If it returns `ErrDrainTimeout`, that goroutine still owns the runtime and must retry shutdown once the outstanding work can settle. To finish writing on just one native TCP connection and keep reading from it, call the transport’s `End(endpoint, urex.Output)`. [Runtime shutdown](../../agents/recipes/shutdown.md) · [Half-close one connection](../native-framed/README.md) · [Automatic lifecycle](../echo/README.md#let-a-context-stop-an-idle-runtime)
