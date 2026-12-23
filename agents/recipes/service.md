# Serve connections with Runtime

Use [Runtime](../surfaces/runtime.md) for connection callbacks. Keep codecs and service policy in the application or protocol package.

1. [Compose the handler graph](../compose.md) before `urex.NewRuntime`. Expose custom runtime-aware children and finalizers. Bound queued sends, effect input and framing storage. `MaxConnections` sizes the read pool. Use `MaxConnectionsMiddleware` to limit admission.
2. Call `Listen`, `ListenFD` or `Connect`. A successful `ListenFD` transfers the fd to the runtime. Setup failure leaves it with you. If a callback requests shutdown after setup, `ListenFD` still returns `nil`. `HandleError` receives any shutdown error.
3. Use `Run(ctx)` for built-in waiting or `Start(ctx)` and `Poll()` for external scheduling. Wait for readiness or back off on idle turns. Other goroutines can cancel the context. Keep lifecycle calls and callbacks on one goroutine.
4. Borrow `HandleData` input only until return. For a [reply](../skills/retry-a-write.md#sending-from-a-handler), check whether `Runtime.Send` accepted a copy before retrying. On `nil` or `iox.ErrWouldBlock`, keep polling without replay. On `ErrSendQueueFull`, save a bounded copy if you need to retry after `HandleWritten` on that connection. Split payloads over `MaxPendingSendBytes` first. `HandleWritten` reports local completion. Your protocol supplies peer acknowledgment.
5. Request `Close` or [shutdown](shutdown.md#runtime) through the runtime. On `ErrDrainTimeout`, retain the runtime and retry shutdown on the same goroutine. Finalize middleware state even if a handler suppresses a notification.

The [echo example](../../examples/echo/main.go) shows construction and timed shutdown. Check accepted sends under pressure, rejection, buffer retention, callback reentry, fd reuse, suppressed disconnect or close callbacks and shutdown retry. [Examples](../../examples/README.md) · [Verification](../verify.md)
