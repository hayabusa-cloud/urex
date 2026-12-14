# Connection Service

Use the [Runtime card](../surfaces/runtime.md) and [composition](../compose.md). Keep service policy and codecs in the application or protocol package.

1. Define the handler graph and middleware order. Expose custom runtime-aware children and finalizers. Select finite send, effect-input and framing bounds; use connection-admission middleware when needed instead of interpreting pool size as an admission limit.
2. Construct `Runtime` and admit listeners and connections through its APIs. `ListenFD` transfers the listener fd on success. A setup error leaves it with the caller. If setup succeeds and callback-requested shutdown later fails, `HandleError` receives that failure and the runtime retains ownership. Keep lifecycle, callbacks, and retirement on one owner.
3. Choose Run for the built-in idle policy, or Start/Poll for external scheduling. An idle caller-driven Poll requires readiness integration or backoff. Cross-goroutine cancellation signals the owner; it does not authorize concurrent lifecycle calls.
4. Borrow Data for the callback. Both `nil` and `ErrWouldBlock` from `Runtime.Send` mean the runtime accepted a copy. Earlier writers can have priority even when a slot is free. Keep polling without replay. `ErrSendQueueFull` rejects before copying. A payload over the byte limit can never fit. For a payload within the limit, retry after `HandleWritten` and check the result. `HandleWritten` reports local completion. Remote application success needs protocol evidence.
5. Request Close/Shutdown through Runtime, preserve outstanding ownership on ErrDrainTimeout, and retry shutdown on the owner. Suppressed handler notifications must not prevent owned middleware state from retiring.

Check accepted-send backpressure versus rejection, buffer retention, callback reentry, descriptor replacement, suppressed Disconnect/Close and shutdown retry. Use the [echo service](../../examples/echo/main.go) and the [example scope index](../../examples/README.md); finish with [verification](../verify.md).
