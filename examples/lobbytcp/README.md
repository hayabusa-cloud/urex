# One lobby across two loops

Give each loop a separate `bridge.Origin` and a `Server`. Construct the bridge over a fresh lobby. Its owner calls `Step` until idle, waits on `Ready` and repeats. Each origin drives `Start` and `Poll` on its own goroutine. During idle periods retry within 200 µs. A local driver rechecks blocked output and remote returns even when no packet arrives.

In [bridge.New](../../lobby/bridge/owner.go), choose `slots` for concurrent sessions and `depth` for outstanding claims and commands per loop. A reply waiting for output still uses one credit. Retirement has its own reservation even when all credits are busy.

An origin chooses its lowest reusable slot through at most six levels of vacancy bits. The owner checks for a duplicate player in at most 65 comparisons, using two links in each claim. These bounds cover the two searches. [BenchmarkClaim](../../lobby/bridge/benchmark_test.go) measures a grant through retirement acknowledgment with one slot free out of 1 or 4,097. Setup and network I/O are excluded.

Each driver step offers at most one reply. A stalled reply moves to the back. The driver keeps running while a return is unread or a reply still needs a turn. Once every remaining reply has stalled, it waits for a write notification or the retry deadline. A write notification renews the pass even if it arrives partway through one.

The example assumes an authenticated, integrity-protected path. Supply the player from the connection binding and check a live grant on each request and output attempt. A raw TCP address alone cannot establish player identity.

The server sends a sequence-zero claim grant first. Then exchange one [match request](../match/README.md) and reply at a time. Each occupies one BinaryStream message. Identical pending commands coalesce. An invalid, conflicting or overloaded exchange closes its connection. The server retires the session on path loss. Replay is scoped to a live session.

Seal each loop before a planned stop. Keep polling while `Pending` and within the chosen grace interval. When `Pending` clears, an idle player can still hold a grant and a local copy can still be in flight. Keep the lobby owner running until every server completes `Shutdown`. Retry an incomplete drain on the same loop.

[Two loopback clients](../testdata/roomview/native_test.go) exercise the shared owner. Spatial views stay local to that owner. [Send outcomes](server_test.go) exercise refusal, accepted submission pressure, revocation and reentrant close.
