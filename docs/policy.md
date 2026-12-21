# Bounded connection policy

A server may need to limit incoming connections, keep a counter for each client and close idle connections. `Policy[S]` handles all three on the goroutine that drives the runtime. Each admitted connection gets its own state of type `S`. Policy checks and cleanup still run when middleware suppresses a handler event.

## Admission and local state

This example counts data callbacks for each connection. The count depends on how TCP divides the input. To count complete messages, [decode them before counting](middleware/README.md#count-and-echo-lines).

```go
type readState struct{ Calls uint64 }

func newCountedRuntime() (*urex.Runtime, error) {
	policy, err := urex.NewPolicy(urex.PolicyOptions[readState]{
		Residents:   128,
		Inbound:     64,
		Outbound:    64,
		Lifetime:    5 * time.Minute,
		IdleTimeout: 30 * time.Second,
	})
	if err != nil {
		return nil, err
	}

	var rt *urex.Runtime
	events := new(urex.ServeMux)
	events.OnData(func(_ context.Context, conn urex.Conn, _ []byte) {
		endpoint, ok := rt.Endpoint(conn)
		if !ok {
			return
		}
		if state, live := policy.Local(endpoint); live {
			state.Calls++
		}
	})
	opts := urex.DefaultRuntimeOptions()
	opts.Policy = policy
	rt, err = urex.NewRuntime(events, opts)
	return rt, err
}
```

Each time data arrives, `rt.Endpoint(conn)` identifies the current connection and `policy.Local(endpoint)` gives the callback access to its counter. If work spans several polls, save the `Endpoint` and look up the state again. Its generation distinguishes this connection from a later one that reuses the same descriptor.

The example allows up to 64 inbound and 64 outbound connections. `Inbound` and `Outbound` count both pending and live admissions. Zero disables that direction. Each connection also needs a slot in the shared `Residents` pool. A stop frees the directional permit, but the slot stays occupied while a callback, runtime operation or reservation still needs it. This can leave a permit available while all resident slots are busy.

For example, returning the last ticket of a stopped, settled connection inside a receipt callback queues the slot for retirement. A `Connect` inside that callback still needs a free slot. The runtime frees the queued slot when the outermost callback returns if no tickets remain. If a slot has exhausted its generation counter, admission retires that slot permanently and returns `ErrWouldBlock`. An immediate retry can use the next free slot.

`Filter` runs before acquisition. `Initialize` receives zeroed state, then admission rules run in declaration order. `Finalize` handles partial initialization on failure and runs once on retirement after successful admission. These policy callbacks must finish without blocking, panicking or calling back into the runtime or policy.

Stop prevents new `Local` lookups. A handler can finish using state it already borrowed until that callback returns. Outside a callback, finish the borrow before any owner operation that can stop the endpoint.

## Guards and deadlines

A *frontier* is a point where the runtime or the caller checks a condition. Set `PolicyRule.At` to one or more frontiers. The policy evaluates pure predicates in declaration order and stops at the first failure.

| Frontier | When to check | On failure |
|---|---|---|
| `AdmissionFrontier` | After initialization, before admitting the connection | Reject the connection. |
| `DeliveryFrontier` | Before delivering data on an inbound or outbound connection | Stop the connection. |
| `SendFrontier` | Before `Runtime.Send` or `TrySend` accepts a write | Stop the connection. |
| `ResumeFrontier` | Before the native transport resumes processing buffered input, or when a caller explicitly checks a continuation | Stop the connection. |

If you drive a continuation yourself, call `policy.Check(endpoint, urex.ResumeFrontier)` immediately before resuming it. Resume only on success. The [guarded reply](../examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait) shows how to check an application permission on each attempt to send a prepared reply.

The example sets a five-minute lifetime and a 30-second idle timeout. `Deadline` replaces the fixed deadline. A zero time disarms it. By default, a raw receive or send completion refreshes `IdleTimeout` when it reports a positive byte count.

To measure activity by completed messages or authentication events, set `ExplicitProgress` and call `Progress` after each qualifying event. `Poll` accounts for raw progress it has already observed before checking idle expiry. Once a connection expires, later progress cannot revive it.

`Poll` services deadlines even without traffic or an application timer. `MaxExpired` bounds scheduled expirations per poll. A frontier check can also stop its own expired endpoint. Manual pollers can use `NextDeadline` for the earliest policy deadline. `Run` considers that deadline and `IdleCeiling` when choosing how long to sleep. Use process-local monotonic deadlines such as `time.Now().Add(d)`.

Policy failures reach `HandleError`. Inside a notification, recursive `Poll` returns `ErrWouldBlock`. `Shutdown` returns `ErrWouldBlock` and defers the stop until the outermost callback returns. Deferred shutdown errors reach `HandleError` separately from the initiating operation's result.

## Reservations and shutdown

`Reserve` books resource units and a ticket before the caller acquires storage. Even a zero-resource booking needs an available ticket. When a free slot exhausts its generation, that call reports `ErrWouldBlock` and a retry can use the next free slot. `ControlReserve` and `ControlReservations` set aside part of the totals for `ReserveControl`, including termination work after stop. The policy preallocates its own accounting. Callers provision their backing storage separately. The native transport charges its backing and sends against this budget. [Native capacity](native.md#capacity)

Framed admission books input before control. If control is unavailable, the runtime returns the input ticket and restores its resource units. The ticket slot has spent one generation, so a later `Reserve` can encounter generation exhaustion at the same occupancy.

Return each ticket once its last use ends. `Shutdown` can return `ErrDrainTimeout` while a ticket keeps a resident alive. Return the ticket and retry on the same owner. A finalizer runs only after those returns, so arrange their release earlier. [Owner observations](observations.md)
