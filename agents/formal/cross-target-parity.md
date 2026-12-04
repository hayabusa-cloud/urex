# Cross-Target Parity Projection

Cross-target parity applies when a `urex` downstream system projects the same protocol onto another runtime target.

## Runtime Semantic Obligations

Both implementations must preserve session duality, outcome cases, route liveness, ownership and exactly-once terminal release. State the runtime assumptions needed for each target.

## Local Boundary

For a generated client, check both its endpoint state machine and the bytes exchanged with its peer. The application protocol defines payload fields, tags and their byte order.

A peer using native `Framed` must read and write the big-endian BinaryStream length prefix before each payload. For example, `Framed` writes `fe 00 fe` before a 254-byte payload. With `ByteStream`, the application chooses the framing and handles partial or coalesced reads. [Native wire format](../../docs/native.md) · [TestNativeShortCommitHeaderBoundary](../../native_test.go)
