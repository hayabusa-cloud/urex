# Spatial interest

`code.hybscloud.com/urex/interest` maintains the values visible to one observer. Each application revision combines a spatial version with the eligibility and payload of each entity. An entity can leave the observer's view while standing still if its eligibility changes.

A `Sender` offers complete `Enter`, `Update` and `Leave` events followed by a `Checkpoint`. A `Receiver` stages the changes and publishes them together at that checkpoint. Reentry gets a fresh observation number. An empty cut still has a checkpoint.

## Applying a cut

A sender and receiver can exchange events directly in memory. Both objects have a single owner. One call to `Step` may advance the source or offer one event.

```go
err := sender.Step(func(o interest.Offer) error {
	return receiver.Apply(o.Event)
})
```

Return `nil` from the sink once it accepts the whole event. If it accepts a prefix, keep the next offset and return `iox.ErrMore`. `Step` reports progress and offers the same event again. Returning `iox.ErrWouldBlock` from the sink accepts zero bytes. An edit or checkpoint keeps its source cut pinned across either retry. An adapter must copy any bytes it keeps after the call and preserve event order. If a reset interrupts a prefix, the adapter must be able to represent that reset or end delivery.

The source and sink can wrap their error signals with `%w`. Call `Step` again after progress. When `Step` returns `iox.ErrWouldBlock`, resume when the source or sink can advance. The offer's entity ID and spatial version are local context for admission. An application can choose its own encoding, scheduling and transport.

`Lookup` reads the last published view. Its bytes are read-only until the next checkpoint, reset or `End`. `NewReceiver` reserves two value slots per entity so staging can proceed while the application still holds the published bytes. [Executable example](example_test.go)

A checkpoint publishes all edits in constant time, even when every key changes. On the first edit to a row, the receiver saves its old value descriptor and links. Lookups follow the last published revision until the checkpoint advances it. A reset drops both roots. The [key index](rows.go) visits at most 65 rows per lookup, one for the root and one per key bit.

Two observers of the same region can publish at different times. After an entity leaves, one peer can still see it while the other has applied its departure. To compare both views at a chosen revision of the same application history, record each answer when its receiver publishes that revision. Copy any value bytes the comparison will need later. [Two-owner regression](framed/observers_test.go)

When a replacement arrives in pieces, use `Receiver.ApplyPart(e, offset, total)`. Start at zero. Each call copies `e.Data` into the unpublished slot and advances the offset by its length. Keep the edit's kind, position, key, observation number and total size fixed until the value is complete. A successor reset can discard a partial replacement. A checkpoint during a partial replacement ends the receiver with `ErrSequence`. [Receiver](receiver.go)

## Supplying the world

`Source.Open` transfers an unread `locus.Subscription` and pins a baseline for that watch's region. Its positive spatial version can be the registration version, its immediate predecessor, or a later version covered by the watch. `Source.Next` pins the next consecutive application revision, including changes to policy or payload alone. Values must stay readable through `Release`. The sender waits for spatial coverage through the cut before it projects the entities. Size `NewSender` for the maximum spatial membership, including ineligible entities.

An entity visible at two consecutive checkpoints keeps its key and observation, even if it left the region and returned between cuts. To give that key to another entity, publish a view without the key first or start a new generation with a reset. A departure still reserves its key while the sender prepares the next view.

The [sender](projection.go) links each observation to its spatial row. If the first entity loses eligibility, capture can still read every remaining observation directly even though the visible positions shift. An entity that leaves the region can recover its observation on reentry before the next cut. Spatial changes compare full IDs in hash buckets, so their cost depends on collisions. A key search visits at most 65 rows.

The sender keeps the longest common prefix of visible entity IDs in order. After capture it checks the old suffix for departures, offers updates in the prefix, then visits the new suffix in order. A checkpoint needs no table copy.

Parents precede children in the key index. The first old row in each branch outside the prefix walks the retained tree to detach that branch. Its descendants can skip the walk because each parent marks its children before their visits. With no common prefix the sender drops the root directly.

For a ready successor with spatial changes already applied and every offer accepted in full, count one `Step` for acquisition, one per spatial member, one per row in each suffix, one per prefix update and one for the checkpoint. If the last of 4,096 members loses eligibility and all others stay visible and unchanged, that takes 4,099 calls.

Even an unchanged view requires a value check for every spatial member. Check permission for the whole target view on each checkpoint attempt, including the entities that needed no update. [Ordered updates](projection_test.go) · [Carried permissions](examples/scene/source_test.go)

The final watch batch can contain crossings through the version immediately before closure. The sender keeps those crossings for the cuts that use them. Later revisions can still change eligibility or payload at that spatial version. If a cut requires a newer spatial version, `Step` returns `locus.ErrClosed`.

For an entity that stays visible, the sender uses `Value.Version` to decide whether to offer an update. Keep the version when reusing the value. Change it whenever the bytes change. A version change offers the whole value even if the bytes are equal.

During normal delivery, a source history gap (`ErrGap`) or a denied offer (`ErrDenied`) starts recovery. `Step` releases any pinned cut before returning. Calling `Sender.Reset` explicitly also releases the cut immediately. A subsequent `Step` offers an anonymous reset.

Applying the reset clears the receiver's view. The next baseline may repeat the last published revision or advance to a later one. Only a published checkpoint raises this lower bound. If recovery fails, end the receiver and close the sender. Retry `Close` when cancellation returns `iox.ErrWouldBlock`. [Source and event contract](interest.go) · [Projection and publication laws](../proofs/Urex/Interest.lean)

## Measuring checkpoints

The sender benchmarks measure complete cuts. An unchanged view of 1, 64 or 4,096 entities produces only a checkpoint. The churn cases keep 8, 64 or 4,096 entities in the region. For a region of size `n`, `shift`, `middle` and `tail` toggle eligibility at positions 0, `n/2` and `n−1`. Each makes one edit per cut. `replace` alternates between two disjoint halves.

The `cluster` case gives all keys 16 shared low bits and toggles the entity at position `min(16, n/2)`. All old suffix keys then pass through the same edge of the retained tree. Compare revisions within each workload. The `middle` and `cluster` cases differ in key layout and, for larger views, in the toggle position.

The receiver benchmarks cover two workloads. One keeps a single entity visible and compares a checkpoint alone with a one-byte update followed by a checkpoint. The other fills every slot, reads and removes the oldest key, replaces it in two parts and checks the old loan before publication. All exclude construction and baseline publication.

```sh
GOWORK=off go test -mod=readonly -run='^$' -bench='^Benchmark(SenderUnchangedCut|SenderChurn|ReceiverCheckpoint|ReceiverTurnover)$' -benchmem -benchtime=200ms -count=10 -cpu=1 -timeout=120s
```
