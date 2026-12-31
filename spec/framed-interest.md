# Framed spatial interest messages

Each BinaryStream message begins with an interest header followed by the bytes of one fragment. The message payload is 41 to 16,384 bytes, including the interest header. Byte offsets in the table start immediately after the BinaryStream length prefix. All multibyte fields are unsigned and big-endian. [Framed transport](../docs/native.md) · [Interest events](../interest/interest.go)

| Bytes (inclusive) | Field |
|---|---|
| 0 | Kind (`1` Enter, `2` Update, `3` Leave, `4` Checkpoint, `5` Reset) |
| 1–8 | Generation |
| 9–16 | Application revision |
| 17–24 | Entity key |
| 25–32 | Observation number |
| 33–36 | Total byte length of the complete value |
| 37–40 | Byte offset of this fragment in that value |
| 41 onward | Fragment bytes |

An Enter or Update carries a whole replacement value. The first fragment starts at offset zero. Each subsequent fragment starts where the previous one ended and repeats the kind, generation, revision, key, observation number and total length. Each fragment of a nonempty value carries at least one byte. An empty value uses one header with zero total length and offset.

Leave carries the generation, revision, key and observation number. Checkpoint carries only the generation and revision. Reset carries only the successor generation. All unused fields are zero, and these three events have no fragment bytes.

Bind a fresh projection to its ordered endpoint with `framed.NewSender` for a boolean check or `framed.NewSenderWithDecision` for a [three-way check](../interest/README.md#checking-permission-before-each-frame). Each `Step` attempts at most one frame. Set the message limit to fit the provider's record and block budget, including the 41-byte header. The disclosure check runs on the owner immediately before each attempted admission. `Identified` tells the check whether an earlier admitted frame on this stream named the observation. [Sender](../interest/framed/sender.go)

If the whole view needs authorization at checkpoint admission, collect the permissions its eligible rows require in `Source.Value` for this binding's pinned cut. An unchanged row still contributes even when it emits no `Update`. A permission drops out when its last row leaves. The `Leave` itself names the observation and needs its own grant. Compare the cut's requirements with the current grants in the checkpoint's disclosure check. If withdrawal comes after admission, the peer can still publish that checkpoint before applying a later reset. [Source contract](../interest/interest.go) · [Disclosure tests](../interest/framed/sender_test.go)

Only `cove.Permit` admits an attempt. On `cove.Hold` or an unknown decision, the sender returns the sealed record and leaves the offer at the same offset. On retry it checks permission again. No wire message or receipt results from a hold.

A denial (`false` or `cove.Reject`) during normal delivery schedules an anonymous reset. If the guard denies the reset or an offer during recovery, `Step` returns a terminal `interest.ErrDenied`. Close the projection to release its source resources. To end the peer's input, drain a connected endpoint with `Framed.End(endpoint, urex.Output)` or stop the endpoint with `Framed.Abort`, and keep driving the runtime. The peer clears its view when it applies a reset or handles input termination. [Projection](../interest/sender.go) · [Framed termination](../docs/native.md#termination)

Each successful frame admission gives the caller its own receipt. Keep it until both `Done` and `Released`, including across a projection reset or endpoint stop. A send failure can leave an incomplete frame on the stream. [Framed output ownership](../docs/native.md#output)

Give each sender one stable slot and call `framed.Arbiter.Step` on their owner. The first sender to obtain a receipt moves to the back. The others keep their order, including senders that lacked capacity on that visit. Starting from A, B, C, let A win and then let C send while B is blocked. B has first choice when its capacity returns. The service bound assumes stable eligibility during each sweep. A terminal sender error aborts that sweep. Handle the error at the reported slot before retrying. Call `Grow` during setup to reserve the slot links. [Arbiter](../interest/framed/arbiter.go) · [Service bound](../proofs/README.md#spatial-interest-checkpoints) · [Independent record returns](../interest/framed/arbiter_test.go)

In a driver, request another visit after an admission or internal progress. After `iox.ErrWouldBlock`, arrange a wake when a source advances, a connection opens, capacity returns or permission changes. The owner of a receipt can return it from `OnReceipt` once it observes both `Done` and `Released`, then wake the driver. Keep servicing outstanding receipts during shutdown. Use a finite retry deadline for transitions that have no wake. [Driver scheduling](service.md#resuming-a-finite-workflow)

One sender can advance its projection on the same visit that another sender admits a frame. With unchanged geometry and empty spatial membership, an empty successor to an empty view takes one sender step to acquire the cut and one to offer its checkpoint. A held checkpoint can be retried with the same pinned cut. The peer publishes it after receiving the complete marker. [Projection](../interest/sender.go) · [Shared-record regression](../interest/framed/arbiter_test.go)

If the sender needs confirmation that the peer applied a checkpoint, the application can report the `Position` the peer published at that checkpoint's `End`. Scope the report to the binding where publication occurred. For example, a reset can put revision 7 in both generation one and generation two. A delayed report of revision 7 fits either publication. A report of generation two, revision 7 on that binding confirms application through the second checkpoint. A later reset or disconnect may already have invalidated the view. [Receiver](../interest/framed/receiver.go)

A report forwarded on a replacement connection can name a checkpoint on the old one. A final receipt can rule out one origin. After a stop, the peer may already have published a marker while its receipt shows `Done` and zero bytes written. Use `Written` once both `Done` and `Released` are true. If the final count is below the committed payload length, the peer could only have published checkpoints preceding that record on this binding. Include the 41-byte interest header in the payload length. A full marker count allows either a peer that has published the checkpoint or one that paused before it. [Receipt bounds](../proofs/Urex/InterestReceiptBounds.lean) · [Reconnect and interrupted-output tests](../interest/framed/reports_test.go)

When driving the codec directly, start `framed.Split` at offset zero. A 41-byte limit carries empty values and control events. Use `Fragment.Encode` to write directly into the two spans of a Framed draft, then commit it. Advance by the data length only when `TrySend` accepts the sealed record. If `last` is true, move to the next event. [Sender fragmentation](../interest/framed/split.go)

If `Borrow` returns `ErrWouldBlock`, retry at the same offset when capacity is available. If `TrySend` returns `ErrNotConnected`, return the sealed record or keep it until the endpoint connects. Check the current grant again on retry. On terminal rejection, return the caller-owned record and propagate the error.

Create one `framed.Receiver` per input with `framed.NewReceiver(entities, maxPayload)`. In `FramedOptions.OnChunk`, pass `chunk.Chunk` to its `Consume` method. For a nonempty fragment, the receiver checks the edit identity, expected offset and total size as soon as the interest header is complete. It copies each payload span directly into the unpublished slot. `Lookup` continues to return the preceding checkpoint, even when a new entity reuses the row. [Receiver](../interest/framed/receiver.go)

Apply a checkpoint or reset only at the `End` of its 41-byte message, even when the final callback has no bytes. Changing only the final offset byte from zero to one invalidates either marker. [Wire model](../proofs/Urex/InterestWire.lean)

Finish any pending replacement before applying a checkpoint. A successor reset may interrupt a replacement and clears both views. The new baseline may use any positive revision at least as large as the last published revision. Its first edit fixes the revision for the rest of the cut, including its checkpoint. A further reset discards that choice. [Receiver contract](../interest/README.md)

Call `Finish` when `OnEnd` reports `urex.Input` or when the binding closes. A runtime handler that owns per-connection receivers can retire them in `FinalizeConn` even if disconnect notifications are suppressed. `Finish` invalidates the view and reports `io.ErrUnexpectedEOF` if an opened message lacks its End or the final fragment leaves a value incomplete. A complete edit awaiting its checkpoint is discarded. When driving BinaryStream decoding yourself, also check the framing decoder's `Finish` for a truncated length prefix. For direct access to borrowed payloads, use `framed.Decode` on complete messages or `framed.Decoder.Consume` on chunks. [Connection finalization](../runtime_bind.go) · [Fragment codec](../interest/framed/wire.go) · [Chunk decoder](../interest/framed/decoder.go)
