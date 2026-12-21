# Owner observations

For a connection count, start with `policy.Stats()`. It reports admissions, rejections, stops, retirements, expirations and current occupancy even when event recording is off.

To see why a stopped connection still occupies a slot, set `PolicyOptions.Observations` to the number of events to retain between drains. Match the stop and retirement by `Slot` and `Generation`. With `ObservationClock` enabled, the difference between their `Elapsed` values gives the time from stop to retirement. Each timestamp measures monotonic time since policy construction.

Enabling the ring also adds counters for target completions, cancellation completions, released blocks and capacity pressure.

| Observation | What happened |
|---|---|
| `AdmittedObservation` / `RejectedObservation` | The policy admitted a connection, refused it or rolled back setup. A rejection before slot assignment has `Slot == -1`. |
| `StoppedObservation` / `RetiredObservation` | Stop prevents new ordinary work. Retirement frees the slot once operations settle and callers return outstanding resources. |
| `TargetObservation` / `CancelObservation` | The owner consumed a native connection target or cancellation completion. Listener and timer completions are outside these counts. |
| `ReleaseObservation` | `Count` provider blocks became reusable. Returning a quota ticket is a separate operation. |
| `ExpiredObservation` / `PressureObservation` | A deadline stopped an endpoint, or an attempt encountered capacity pressure. Retrying can count again. |

Call `n := policy.DrainObservations(dst)` on the goroutine that drives the runtime. It copies the oldest records into `dst[:n]` and frees their ring slots. An asynchronous exporter can read that slice while the runtime continues. Wait for the exporter to finish before reusing the slice.

A full ring drops the incoming record and increments `Stats().Dropped`. Totals continue to count events and cleanup proceeds. After a drop, the drained records give an incomplete history. `Stats().Overflow` means a counter saturated. [Policy guide](policy.md) · [Measurement guide](performance.md)
