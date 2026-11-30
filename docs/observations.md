# Owner observations

Set `PolicyOptions.Observations` to the number of events the owner should retain between drains. With a zero capacity, `Policy.Stats()` still reports admitted and rejected connections, stops, retirements, expiries and current occupancy. Enabling the ring adds counters for target completions, cancel completions, released blocks and capacity pressure. Enable `ObservationClock` to include monotonic time elapsed since policy construction in each retained record.

| Observation | What happened |
|---|---|
| `AdmittedObservation` / `RejectedObservation` | Admission was published, refused or rolled back. A rejection before identity acquisition has `Slot == -1`. |
| `StoppedObservation` / `RetiredObservation` | Stop revoked new ordinary work. Retirement freed the resident after host operations settled and outstanding resources were returned. |
| `TargetObservation` / `CancelObservation` | The owner consumed a native connection target or cancellation completion. Listener and timer completions are outside these counts. |
| `ReleaseObservation` | `Count` provider blocks became reusable. Returning a quota ticket is a separate operation. |
| `ExpiredObservation` / `PressureObservation` | A deadline stopped an endpoint, or an attempt encountered capacity pressure. Retrying can count again. |

Call `n := policy.DrainObservations(dst)` on the runtime owner. It removes the oldest records and copies them into `dst[:n]`. The records carry scalar values, including the endpoint slot and generation. If an exporter reads that slice asynchronously, wait until it finishes reading before reusing the storage.

A full ring drops the incoming record and increments `Stats().Dropped`. Totals continue to count events and cleanup proceeds. After a drop, the drained records give an incomplete history. `Stats().Overflow` means a counter saturated. [Policy guide](policy.md) · [Measurement guide](performance.md)
