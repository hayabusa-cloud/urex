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

Call `framed.Split` with offset zero and the available message size, including the header. It borrows the next bytes from the event. If admission succeeds, advance by the fragment’s data length or finish the event when `last` is true. On refusal, retry from the same offset. A 41-byte limit carries empty values and control events. [Sender fragmentation](../interest/framed/split.go)

`framed.Fragment.Encode` writes one message directly into the two spans of a Framed draft. `framed.Decode` reads a complete message and returns a fragment whose data borrows the payload. After assembling a full Enter or Update value, the receiver can apply it as one interest event. [Fragment codec](../interest/framed/wire.go)

Framed may split the header or payload across callbacks. Apply a checkpoint or reset only at the `End` of its 41-byte message, even when the final callback has no bytes. Changing only the final offset byte from zero to one invalidates either marker. [Wire model](../proofs/Urex/InterestWire.lean)

Finish any pending replacement in the current generation before applying a checkpoint. A reset for the successor generation may interrupt a replacement. It clears both the published view and the staged edits. The first checkpoint in the new generation must have a positive revision at least as large as the last published revision. [Receiver contract](../interest/README.md)
