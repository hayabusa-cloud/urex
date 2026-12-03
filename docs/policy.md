# Bounded connection policy

Use `Policy[S]` to give each admitted connection typed local state, enforce limits in either direction, and check deadlines on the runtime owner. Policy checks and cleanup run even when middleware suppresses a handler event.

## Admission and local state

This runtime counts data callbacks per connection. A TCP read may contain part of a message or several messages.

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

`Inbound` and `Outbound` bound in-progress and live admissions. Zero disables that direction. Both directions use the same `Residents` pool. An inbound connection can take the last slot while an outbound permit is still available. Logical stop frees the directional permit. A stopped connection still occupies its slot while a callback, host operation or reservation holds it. Keep the `Endpoint` for work spanning owner turns. Its generation identifies the admission even if the kernel reuses the descriptor carried by `Conn`.

Returning a stopped, settled connection’s last ticket inside a receipt callback queues the slot for retirement. A `Connect` inside that callback needs an already free slot. At outermost return the runtime frees the queued slot if it still has no tickets. If admission encounters an exhausted generation, that attempt returns `ErrWouldBlock` and permanently retires the slot. An immediate retry can use the next free slot.

`Filter` runs before acquisition. `Initialize` receives zeroed state, then admission rules run in declaration order. `Finalize` handles partial initialization on failure and runs once on retirement after successful admission. These policy callbacks must finish without blocking, panicking or calling back into the runtime or policy.

Stop prevents new `Local` lookups. A handler can finish using state it already borrowed until that callback returns. Outside a callback, finish the borrow before any owner operation that can stop the endpoint.

## Guards and deadlines

Set `PolicyRule.At` to the frontiers where a predicate must hold. Rules are pure and checked in order. A failed admission rule rejects the connection. A failed `DeliveryFrontier` or `SendFrontier` rule stops the connection. Delivery rules cover inbound and outbound connections. A custom continuation owner calls `Check(endpoint, urex.ResumeFrontier)` immediately before resuming it.

`Deadline` replaces the fixed deadline. Pass a zero time to disarm it. `IdleTimeout` refreshes on positive raw I/O completion. Select `ExplicitProgress` and call `Progress` after a qualifying message or authentication event to use that event as the idle signal. `Poll` accounts for reaped raw progress before checking idle expiry. Once expiry is established, later progress cannot revive the endpoint.

`Poll` services deadlines even without traffic or an application timer. `MaxExpired` bounds scheduled expirations per poll. A frontier check can also stop its own expired endpoint. Manual pollers can use `NextDeadline` for the earliest policy deadline. `Run` considers that deadline and `IdleCeiling` when choosing how long to sleep. Use process-local monotonic deadlines such as `time.Now().Add(d)`.

Policy failures reach `HandleError`. Inside a notification, recursive `Poll` returns `ErrWouldBlock`. `Shutdown` returns `ErrWouldBlock` and defers the stop until the outermost callback returns. Deferred shutdown errors reach `HandleError` separately from the initiating operation's result.

## Reservations and shutdown

`Reserve` books resource units and a ticket before the caller acquires storage. Even a zero-resource booking needs an available ticket. When a free slot exhausts its generation, that call reports `ErrWouldBlock` and a retry can use the next free slot. `ControlReserve` and `ControlReservations` set aside part of the totals for `ReserveControl`, including termination work after stop. The policy preallocates its own accounting. Callers provision their backing storage separately. The native transport charges its backing and sends against this budget. [Native capacity](native.md#capacity)

Framed admission books input before control. If control is unavailable, the runtime returns the input ticket and restores its resource units. The ticket slot has spent one generation, so a later `Reserve` can encounter generation exhaustion at the same occupancy.

Return each ticket once its last use ends. `Shutdown` can return `ErrDrainTimeout` while a ticket keeps a resident alive. Return the ticket and retry on the same owner. A finalizer runs only after those returns, so arrange their release earlier. [Owner observations](observations.md)
