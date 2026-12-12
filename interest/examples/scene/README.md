# Room visibility

One owner installs each change at a new revision. The actor list stays fixed. A seat change can reveal an actor without moving it. An update can move an actor and hide it at the same instant.

1. Construct the world with distinct actor keys. Check `CanSeat` on the admission turn. Record only effective joins and departures. Reserve one revision per live seat for departure.
2. Attach one view per live observer. Use a new membership identity for every admission. Provisioning allocates. Retry a blocked watch through `Step` without changing the seat.
3. Authorize each disclosure. A permit must remain valid through the callback and immediate application. Deny named removals or anonymous resets separately when necessary.
4. Keep the pointer returned by `Attach`. Compare `Position` only within that view. Finish reading borrowed values before stepping again. On departure, close the returned view until cancellation completes. Close the world after all seats and views have retired.

## Checkpoint permissions

Each attempt checks the visible actors in declaration order, including unchanged values, then asks for permission to publish the marker. The first refusal decides the outcome. If the first actor must wait and the second is denied, the view waits. A retry starts at the first actor because any grant may have changed.

Each view [indexes](targets.go) the actors in the receiver’s staged image. Accepted entries and departures change the index. A reset empties it. The permission check skips empty branches. Opening a view and copying a changed image can still touch all actors.

[`BenchmarkCheckpoint`](benchmark_test.go) measures a change outside the region through local publication with two visible actors in worlds of 64 and 4,097. [Projection tests](source_test.go) compare the check order with a scan of the actor list.

## Catching up

Each revision changes one actor. Opening a view copies the current rows into a private baseline. Each subsequent read replaces just the changed row. A blocked view keeps its borrowed bytes even after the world has moved on.

Suppose a teammate moves into range and back out while you are catching up. If they keep their seat and policy permits, you see an entry followed by a removal. If they have since left the room, the entry would disclose a retired membership. The view publishes any earlier permitted checkpoints, then resets before that entry. [Replay tests](replay_test.go)

If a player leaves and rejoins while a removal waits, the next attempt still asks for permission to remove the old observation. The sender supplies the observation number. Only the changed actor can leave a fixed view, so the view saves just that actor’s previous membership and value version until the sender releases the revision.

With history depth `H`, a view exactly `H` revisions behind can still read its next change. A larger gap requires a reset and a fresh baseline. A slow watch can also fill the separate Locus history. If a move returns `iox.ErrWouldBlock`, service the watches and retry. The refused move consumes no revision.

For `N` actors and `V` view slots, the scene reserves `N(V + 1) + H − 1` rows, each with room for `Payload` bytes. The head and each view take `N` rows. The last `H − 1` overwritten rows let the scene reconstruct every recent image. A separate index records the actor, row location and spatial version for each of the last `H` changes. Locus, sender and receiver storage are counted separately. [History tests](history_test.go)
