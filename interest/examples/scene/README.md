# Room visibility

One owner installs each change at a new revision. The actor list stays fixed. A seat change can reveal an actor without moving it. An update can move an actor and hide it at the same instant.

1. Construct the world with distinct actor keys. Check `CanSeat` on the admission turn. Record only effective joins and departures. Reserve one revision per live seat for departure.
2. Attach one view per live observer. Use a new membership identity for every admission. Provisioning allocates. Retry a blocked watch through `Step` without changing the seat.
3. Authorize each disclosure. A permit must remain valid through the callback and immediate application. Deny named removals or anonymous resets separately when necessary.
4. Keep the pointer returned by `Attach`. Compare `Position` only within that view. Finish reading borrowed values before stepping again. On departure, close the returned view until cancellation completes. Close the world after all seats and views have retired.

## Retiring a view

A player can leave and rejoin before the old view finishes closing. `Leave` ends access immediately and returns the player’s current view, if any. A terminal error from `Step` also ends access, while the player keeps the seat. In either case, call `Close` on the original pointer until it succeeds. Closing an older view leaves its replacement alone.

Each actor can have one live view. Every outstanding view holds a slot, even before its first `Step`. With two slots, a retired view and its live replacement fill the world’s view capacity. Another player can take a seat, but `Attach` returns `iox.ErrWouldBlock` until a slot is returned. A duplicate attachment for a live view returns `interest.ErrInvalid` even at capacity. World shutdown waits for all seats and views. [Retirement tests](retirement_test.go)

The actor records its live slot, so departure never scans the other views. Provisioning a view and clearing its private image still depend on the actor count. [Seat turnover benchmark](benchmark_test.go)

## Checkpoint permissions

Each attempt checks the visible actors in declaration order, including unchanged values, then asks for permission to publish the marker. The first refusal decides the outcome. If the first actor must wait and the second is denied, the view waits. A retry starts at the first actor because any grant may have changed.

Each view [indexes](targets.go) the actors in the receiver’s staged image. Accepted entries and departures change the index. A reset empties it. The permission check skips empty branches. Opening a view and copying a changed image can still touch all actors.

With 65 actors the index uses two words. The first bit in the root points to a second word for the first 64 actors. The next root bit represents the last actor directly. The check visits the child before returning to that bit.

[`BenchmarkCheckpoint`](benchmark_test.go) measures a change outside the region through local publication with two visible actors in worlds of 64 and 4,097. [Projection tests](source_test.go) compare the check order with a scan of the actor list.

## Catching up

Opening a view copies the current seats and values into a private image. A blocked view keeps its borrowed bytes even as the world advances. Each later revision changes one actor’s seat or value.

A seat change records the room and membership once. From an empty seat, install that membership. From that membership, clear the seat. The same rule works in reverse. Recording and replaying either change leaves the payload in place. Publishing a newly visible actor can still copy its bytes. [Seat replay benchmark](benchmark_test.go)

Suppose a teammate moves into range and back out while you are catching up. If they keep their seat and policy permits, you see an entry followed by a removal. If they have since left the room, the entry would disclose a retired membership. The view publishes any earlier permitted checkpoints, then resets before that entry. [Replay tests](replay_test.go)

If a player leaves and rejoins while a removal waits, the next attempt still asks for permission to remove the old observation. The sender supplies the observation number. Only the changed actor can leave a fixed view, so the view saves just that actor’s previous membership and value version until the sender releases the revision.

With history depth `H`, a view exactly `H` revisions behind can still read its next change. A larger gap requires a reset and a fresh baseline. A slow watch can also fill the separate Locus history. If a move returns `iox.ErrWouldBlock`, service the watches and retry. The refused move consumes no revision.

For `N` actors and `V` view slots, the head and private images take `N(V + 1)` seats and as many values. A ring of `H` changes lets a reader advance from its private image. To reconstruct the retained images from the head, only value updates among the newest `H − 1` changes need a saved payload. That gives a total of `N(V + 1) + H − 1` value slots of up to `Payload` bytes each. Locus, sender and receiver storage are separate. [History tests](history_test.go)
