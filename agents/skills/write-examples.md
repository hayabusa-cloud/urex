# Write examples

Choose one question a caller can answer by running the example. Put a short public API example in `example_test.go` and a standalone command in `examples/<topic>/main.go`. Use existing dependencies and supply all inputs a reader needs. [Existing examples](../../examples/README.md)

- Show the call, its observable result, and the caller’s next action. Name who drives pending work and who releases acquired resources.
- If the example sends data, distinguish acceptance from rejection. Under submission pressure `Runtime.Send` can accept a copy and return `iox.ErrWouldBlock`. Let the owner poll it. `ErrSendQueueFull` rejects before copying. [Send rules](../core.md#admission-and-outcomes)
- For subscriptions, inspect `More` independently of `HasValue` and `EventErr`. For `sess` endpoint examples, use the transport’s success and would-block cases. Keep the socket codec with the protocol that uses it.

Give the reader the command and expected behavior. Compile the example and execute the behavior it claims. Identify any native check that still requires Linux with `io_uring`. [Verification](../verify.md)
