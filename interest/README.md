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

`Lookup` reads the last published view. Its bytes are read-only until the next checkpoint, reset or `End`. `NewReceiver` reserves two value slots per entity so staging can proceed while the application still holds the published bytes. A checkpoint with no edits advances `Position` in constant time. [Executable example](example_test.go)

Two observers of the same region can publish at different times. After an entity leaves, one peer can still see it while the other has applied its departure. To compare both views at a chosen revision of the same application history, record each answer when its receiver publishes that revision. Copy any value bytes the comparison will need later. [Two-owner regression](framed/observers_test.go)

When a replacement arrives in pieces, use `Receiver.ApplyPart(e, offset, total)`. Start at zero. Each call copies `e.Data` into the unpublished slot and advances the offset by its length. Keep the edit's kind, position, key, observation number and total size fixed until the value is complete. A successor reset can discard a partial replacement. A checkpoint during a partial replacement ends the receiver with `ErrSequence`. [Receiver](receiver.go)

## Supplying the world

`Source.Open` transfers an unread `locus.Subscription` and pins a baseline for that watch's region. Its positive spatial version can be the registration version, its immediate predecessor, or a later version covered by the watch. `Source.Next` pins the next consecutive application revision, including changes to policy or payload alone. Values must stay readable through `Release`. The sender waits for spatial coverage through the cut before it projects the entities. Size `NewSender` for the maximum spatial membership, including ineligible entities.

The final watch batch can contain crossings through the version immediately before closure. The sender keeps those crossings for the cuts that use them. Later revisions can still change eligibility or payload at that spatial version. If a cut requires a newer spatial version, `Step` returns `locus.ErrClosed`.

For an entity that stays visible, the sender uses `Value.Version` to decide whether to offer an update. Keep the version when reusing the value. Change it whenever the bytes change. A version change offers the whole value even if the bytes are equal.

During normal delivery, a source history gap (`ErrGap`) or a denied offer (`ErrDenied`) starts recovery. `Step` releases any pinned cut before returning. Calling `Sender.Reset` explicitly also releases the cut immediately. A subsequent `Step` offers an anonymous reset.

Applying the reset clears the receiver's view. The next baseline may repeat the last published revision or advance to a later one. Only a published checkpoint raises this lower bound. If recovery fails, end the receiver and close the sender. Retry `Close` when cancellation returns `iox.ErrWouldBlock`. [Source and event contract](interest.go) · [Projection and publication laws](../proofs/Urex/Interest.lean)

## Measuring checkpoints

The sender benchmark measures a complete successor cut with unchanged values at 1, 64 and 4,096 visible entities. It checks that only the checkpoint is offered after the baseline. The receiver benchmark keeps one entity visible, varies the number of reserved slots, and compares a checkpoint alone with a one-byte update followed by a checkpoint. Both exclude construction and baseline publication.

```sh
GOWORK=off go test -mod=readonly -run='^$' -bench='^Benchmark(SenderUnchangedCut|ReceiverCheckpoint)$' -benchmem -benchtime=200ms -count=10 -cpu=1 -timeout=120s
```
