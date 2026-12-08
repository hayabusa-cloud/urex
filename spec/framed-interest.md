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

Start `framed.Split` at offset zero. The message size limit includes the header. A 41-byte limit carries empty values and control events. Use `Fragment.Encode` to write directly into the two spans of a Framed draft, then commit it. Advance by the data length only when `TrySend` accepts the sealed record. If `last` is true, move to the next event. [Sender fragmentation](../interest/framed/split.go)

If `Borrow` returns `ErrWouldBlock`, retry at the same offset when capacity is available. If `TrySend` returns `ErrNotConnected`, the caller can keep the sealed record and retry it once connected, or return it. On terminal rejection, return the caller-owned record and propagate the error. On success, return the receipt once both `Done` and `Released` hold. [Framed output ownership](../docs/native.md#output)

`framed.Decode` borrows the payload of a complete message. For input delivered across callbacks, `framed.Decoder.Consume` checks the header against the declared message length as soon as the header is complete. Each payload span it returns borrows the current chunk at its absolute offset in the value. Apply an Enter or Update after assembling all its contiguous, matching spans. [Fragment codec](../interest/framed/wire.go) · [Incremental decoder](../interest/framed/decoder.go)

Apply a checkpoint or reset only at the `End` of its 41-byte message, even when the final callback has no bytes. Changing only the final offset byte from zero to one invalidates either marker. [Wire model](../proofs/Urex/InterestWire.lean)

Finish any pending replacement before applying a checkpoint. A successor reset may interrupt a replacement and clears both views. The new baseline may use any positive revision at least as large as the last published revision. Its first edit fixes the revision for the rest of the cut, including its checkpoint. A further reset discards that choice. [Receiver contract](../interest/README.md)
