# Comparing players’ views of a room

Players A and B are already within sight of each other. When B joins A’s room, B appears in A’s view. Leaving the room removes B from that view. Rejoining gives B a new observation number. Neither player has moved. [Stationary players test](direct_test.go)

The [lobby owner](../lobbytcp/README.md) can decide the next request while a player’s view is still catching up. These tests compare the membership changes with the [scene](../../interest/examples/scene/README.md) each player eventually sees.

## Catching up after a membership change

In `TestRetainedReplayWindow`, A misses two changes that both fit in history. If B joined and left, the first missed checkpoint would show a seat that has already expired. A resets. If B left and rejoined, A can remove the seat it already saw, then observe B’s new seat in the same view generation.

In `TestDeparturePermissionAfterRejoin`, B rejoins while A waits for permission to name the departure. The retry identifies B’s old seat. When permission is denied, A receives an anonymous reset and a fresh view of the room.

## Comparing two views at one revision

A client asks whether A and B could see each other at a particular revision. A reports first. B then moves out of range, and A publishes the change before B reports the original view. Reading the latest answer from each player would mix two revisions.

The [server](compare.go) uses `tempo.Both` to remember the first answer at or beyond the requested revision for each seat. It keeps a visibility bit and a revision number. No borrowed bytes survive the lookup. If either seat skipped the revision, the client receives `interest.ErrGap` in the reply.

Between receiving the question and sending the reply, the server calls `urex.AwaitObservationExpr`. After a publication or permission change, the owner calls `SessionHandler.WakeSession` with the original peer. A late wake for an earlier connection cannot advance its replacement.

Both seats must allow the read. On `cove.Hold`, the handler keeps the same suspension for another attempt. A skipped revision settles the question even before the other seat reports. A refusal ends the role without a reply, even if the other seat is still waiting. [Run the three cases](compare_test.go)

## Run the integration tests

The root module’s `go test ./...` includes these tests. To run just this example from the repository root, use the following commands.

```sh
GOWORK=off go test -mod=readonly -timeout 120s ./examples/roomview
GOWORK=off go test -mod=readonly -race -timeout 120s ./examples/roomview
GOWORK=off go test -mod=readonly -run '^$' -bench RoomRoundTrip -benchmem -timeout 120s ./examples/roomview
```

## Compare the direct and TCP paths

The [loopback tests](native_test.go) assign one player to each of two listeners. Both loops send commands to a single room owner. In `TestTwoLoops`, A joins, then the owner closes the room to new players. B gets the same refusal when retrying under the other spelling after the room reopens. A fresh request lets B join.

The test also pauses local views while B leaves and rejoins twice. Both command loops keep answering. The direct run publishes every change. On the TCP side, A has fallen four revisions behind a history of three, so A's view resets. The test compares the roster and copied values at the same world revision. Each view tracks its own generation. Only decisions travel over TCP.

In `TestRefusalCrossesRetry`, A leaves while B's first refusal is still unread. B retries by code, reads the refusal and sends a fresh request by path. The retry still holds B's only bridge credit. Replaying it must leave the room empty. If B still has permission, the fresh request creates a new room generation. If permission has expired, the connection closes without another reply or a change to the view.

In `TestRoomRoundTrip` and the benchmark, A stays in the room. B asks to join, uses the exact seat from the reply to leave and repeats. Each command must advance the world by one revision. The test checks the published seats and bytes at that revision. In `TestUnchangedFill`, two extra fills also succeed and leave both players visible. The revision stays put, exposing the missing departure and reentry.

The direct case calls the lobby owner with a typed request. The owner returns the decision directly, so the decision and reply share a timestamp. The TCP cases also include the client, encoding, code dispatch, permission checks, cross-loop handoff and polling delays. Each interval starts at issue and ends at owner return, reply read or convergence of the local views. The owner services views after the reply. Checking the resulting publication counts toward total time per operation and throughput, outside the three sampled intervals. Percentiles cover the last 4,096 turns or the entire sample if shorter.

Setup includes both claims. The first player joins before a 100 ms idle interval that measures CPU time for the whole process. On an idle poll each TCP loop uses [`iox.Backoff`](https://code.hybscloud.com/iox) with a 20 µs base and a 100 µs cap before jitter. Progress resets the delay. The delayed TCP case pauses the owner for at least 200 µs after each timed client write and reports the actual pause. For two actors, two views and three retained revisions, the scene reserves eight rows with one payload byte each. [Scene storage](../../interest/examples/scene/README.md)
