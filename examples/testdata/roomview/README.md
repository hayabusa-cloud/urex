# A room with stationary players

[The owner](direct_test.go) observes actual membership changes between commands. It can settle a request immediately while another observer waits. Players A and B overlap in space from the start. A sees B enter when B joins, lose visibility on departure and acquire a new observation on reentry.

In `TestRetainedReplayWindow`, A misses two changes that both fit in history. If B joined and left, the first missed checkpoint would show a seat that has already expired. A resets. If B left and rejoined, A can remove the seat it already saw, then observe B’s new seat in the same view generation.

In `TestDeparturePermissionAfterRejoin`, B rejoins while A waits for permission to name the departure. The retry identifies B’s old seat. When permission is denied, A receives an anonymous reset and a fresh view of the room.

The root and interest modules can be released independently. This integration test intentionally lives under `testdata` so standalone module consumers need no checkout overrides. Select it explicitly from the repository root on a supported Linux host.

```sh
work=$(mktemp -d)
GOWORK=off go -C "$work" work init "$PWD" "$PWD/interest"
GOWORK="$work/go.work" go test -mod=readonly -timeout 120s ./examples/testdata/roomview
GOWORK="$work/go.work" go test -mod=readonly -race -timeout 120s ./examples/testdata/roomview
GOWORK="$work/go.work" go test -mod=readonly -run '^$' -bench RoomRoundTrip -benchmem -timeout 120s ./examples/testdata/roomview
```

The [loopback test](native_test.go) assigns one player to each of two listeners. Both loops send commands to a single room owner. A joins, then the owner closes the room to new players. B gets the same refusal when retrying under the other spelling after the room reopens. A fresh request lets B join.

The test also pauses local views while B leaves and rejoins twice. Both command loops keep answering. The direct run publishes every change. On the TCP side, A has fallen four revisions behind a history of three, so A's view resets. The test compares the roster and copied values at the same world revision. Each view tracks its own generation. Only decisions travel over TCP.

The benchmark alternates one player joining and leaving while the other stays. Each operation includes opening or closing a view. The measured intervals start at issue and end at owner return, client reply and convergence of the local views, respectively. The owner services the views after the reply. Percentiles cover the last 4,096 operations or the entire sample if shorter. The TCP case includes client work and idle polling delays.

Setup includes both claims. The first player joins before a 100 ms idle interval that measures CPU time for the whole process. On an idle poll each TCP loop uses `iox.Backoff` with a 20 µs base and a 100 µs cap before jitter. Progress resets the delay. The delayed TCP case pauses the owner for at least 200 µs after each timed client write and reports the actual pause. For two actors, two views and three retained revisions, the scene reserves eight rows with one payload byte each. [Scene storage](../../../interest/examples/scene/README.md)
