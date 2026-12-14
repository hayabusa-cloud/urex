# Native framed streams

Use `Framed` for bounded TCP messages in the BinaryStream wire format. Bind it through `RuntimeOptions.Framed` with a `Policy[S]` of the same resident capacity. The runtime owner drives I/O and all callbacks. `OnChunk` or an `Inbox` delivers input, and `OnReceipt` reports output. Lifecycle handlers still apply. `Runtime.Send` returns `ErrFramedOnly`. For an application-defined wire format, use a [raw byte stream](transports.md#raw-streams).

The profile supports one listener, big-endian BinaryStream headers and payloads up to 16 KiB. Its decoder and socket operations share 8 KiB provider blocks. Kernel socket copies still apply. Use policy deadlines for expiry. This profile rejects application timers and a second listener. [Two-direction TCP example](../examples/native-framed/README.md)

## Output

`Borrow` lends up to two segments of reusable storage. Initialize every byte in the prefix you commit and finish using all writable views before `Commit` or `Abort`. This helper returns a receipt on acceptance and releases its storage on rejection.

```go
func sendFrame(frames *urex.Framed, endpoint urex.Endpoint, payload []byte) (urex.Receipt, error) {
	draft, err := frames.Borrow(endpoint, len(payload))
	if err != nil {
		return urex.Receipt{}, err
	}
	n := copy(draft.Bytes(0), payload)
	copy(draft.Bytes(1), payload[n:])
	record, err := draft.Commit(len(payload))
	if err != nil {
		_ = draft.Abort()
		return urex.Receipt{}, err
	}
	receipt, err := frames.TrySend(endpoint, record)
	if err != nil {
		_ = record.Return()
	}
	return receipt, err
}
```

`Borrow` returning `ErrWouldBlock` acquires nothing. Once a callback requests runtime shutdown, new borrows on every endpoint return `ErrClosed`, including empty drafts. If you seal a draft you already hold, `TrySend` returns `ErrClosed` and you still own the record.

`TrySend` transfers ownership only on success. While an outbound connection is pending, it returns `ErrNotConnected`. You can return the record or retry the same handle once the connection succeeds. Returning the record invalidates every copy of its handle, even if the slot later holds another sealed record.

The owner queues whole records in the order `TrySend` accepts them, including empty messages, and handles submission pressure and partial writes. A runtime shutdown request ends further send submissions, including retries of an unwritten suffix. An already submitted range can still reach the peer. If the connect fails, its error is visible through the inbox during `HandleError`, and further sends return `ErrClosed`.

| `receipt.Observe()` | What the caller can do |
|---|---|
| `Done` | Read the final local `Err`. `Written` counts observed payload bytes and excludes the header. Even with zero payload bytes written, part or all of the header may have been sent. |
| `Released` | The host has finished using the backing. The final `Written` includes payload bytes already credited at the shutdown request, plus any payload bytes later credited to the SEND outstanding at that point. A header-only SEND contributes zero. |
| `Done && Released` | Call `receipt.Return()` once to free the record slot and its original reservation. |

`OnReceipt` can run again when release follows an earlier outcome. A terminal send failure stops the endpoint before the callback. The caller can still return other completed receipts and previously taken messages. A draft borrowed before stop stays writable until `draft.Abort()` or `draft.Commit(n)` succeeds. If you commit it after stop, return the sealed record. `HandleError` receives the initiating error even if the callback calls `Framed.Abort`. Peer acknowledgment requires an application protocol.

## Input and termination

`OnChunk` receives read-only `Data` with `Begin` and `End` flags. A partial header produces no callback. A complete header can produce `Begin` with no payload yet. An empty message has both flags. Consume the bytes before returning, or call `Retain` on a nonempty chunk during the callback. The resulting `InputLoan` keeps that range valid through stop until `Return`.

With one input block, a retained loan pauses the next receive. With more blocks, the owner can receive into an unused suffix and rotate to a free block while older ranges remain borrowed. The decoder checks resume and delivery guards as it advances. Oversized messages and EOF in a partial frame stop the connection.

## Whole-message input

Set `FramedOptions.Messages` to the maximum number of assembling, queued and caller-held messages combined. Leave `OnChunk` nil. Get the endpoint's queue with `frames.Inbox(endpoint)`. `Take` transfers one complete message with read-only payload segments, including an empty message with zero segments.

```go
func consumeNext(inbox urex.Inbox, consume func([]byte)) error {
	message, err := inbox.Take()
	if err != nil {
		return err
	}
	for i := range message.Segments() {
		consume(message.Bytes(i))
	}
	return message.Return()
}
```

`Take` returns `ErrWouldBlock` for an open, empty queue and `io.EOF` after clean EOF and the last queued message. Taking frees a queue position. Returning the message frees its slots and backing. At the outstanding-message limit even EOF can wait for a return. `AssemblyTimeout` starts at the first consumed header byte and is checked on the owner independently of the fixed and idle deadlines. [Whole-message workflow](../examples/workflow/README.md)

## Capacity

`FramedOptions` defaults to 128 residents, eight output blocks and eight record slots per resident, and 64 decoder calls per endpoint per poll. Admission reserves the resident's input and host request capacity. A draft books output capacity for its original size, including the header. Committing fewer bytes or releasing physical blocks at completion keeps that charge in place until the record or receipt is returned.

The runtime keeps one request context for queued writes across all endpoints. A quiet read on every endpoint can fill the ordinary pool and still leave this context available. A write needs a submission queue entry too. Until the write and any cancellation naming it settle, another writer needs an ordinary context or must wait. The reserve adds no per-resident charge.

The pump starts the next sweep with the first refused prepared read or write. If a front read waits while one write posts and another waits, the writer order advances and the read order stays put. A locally completed empty record does not advance writers. With no refusal, both orders reset to slot zero. Each resident gets one decode quantum. When the orders differ, a read visited before its buffered input drains may rearm on the next sweep.

With `N` residents and one shared post available per sweep, a continuously eligible read or write gets a turn within `2N` sweeps. Two shared posts per sweep reduce that bound to `N`. With only the writer reserve and an SQ entry, writers still get a turn within `N` sweeps. A reader keeps its place through those sweeps. The shared capacity that guarantees its turn can accumulate across them. These [submission bounds](../spec/service.md#native-send-admission) assume continued polling and stable eligibility. An in-flight read can hold its context indefinitely. [Mixed traffic](../spec/service.md#reads-under-unrestricted-write-contention)

Let `N` be residents, `I` input blocks per resident, `B` output blocks per resident and `Q` output record slots per resident. In chunk mode, zero `InputBlocks` selects `I = 1`. One draft can borrow at most `L = min(B, ceil(MaxMessage / 8192))` blocks. Sending and retaining receipts one at a time can charge `K = Q * L` block units per resident even as physical output blocks return to use.

| Policy option | Capacity for all residents and output checkouts |
|---|---|
| `Budget.Bytes`, `Budget.Blocks` | `N * (8192 * (I + K) + 8 * Q)` bytes and `N * (I + K)` blocks |
| `Budget.Records`, `Budget.Spans`, `Budget.Receipts` | `N * Q` records, `N * (K + Q)` spans and `N * Q` receipts |
| `Budget.Requests` | `4 * N` total, including `ControlReserve.Requests = 2 * N` |
| `Reservations` | `N * (Q + 2)` total, including `ControlReservations = N` |

Add one waiter and one reservation slot per simultaneous chunk loan, plus any resources the application reserves. Smaller budgets can cause earlier `ErrWouldBlock`. Size products must fit `int`. The one-resident example uses one input block, two output blocks and one output record. Its budget is 24,584 bytes, three blocks, one record, three spans, four requests and one receipt, with three reservation slots. [Example configuration](../examples/native-framed/main.go)

For whole-message input, let `T = Messages` and `P = 1 + ceil((MaxMessage − 1) / 8192)`. Zero `InputBlocks` selects the minimum `I = T * P`. Add `N * T` records, waiters and reservation slots each, and `N * T * P` spans. Input backing is already included in `I`. `InboxSlots` bounds queued messages and defaults to `T`. The decoder reserves a queue position and metadata before consuming the first header byte. A 16 KiB payload starting in the last byte of a block spans three blocks, so two outstanding messages can need six. [Packing bound](../proofs/Urex/Packing.lean)

## Termination

`End(endpoint, urex.Output)` rejects new output and drains accepted frames before closing the write half. `End(endpoint, urex.Input)` abandons decoding and queued input, including messages queued before peer EOF. An already-drained clean EOF and an earlier failure retain their causes. `OnEnd` reports the ended direction. Once both directions have ended, the runtime can close the connection.

Taking the last queued message after EOF can invoke `OnEnd` before `Take` returns. If a callback requests shutdown, the runtime defers it until the outermost callback returns and stops further input delivery. The caller still owns the taken message. `Abort(endpoint)` stops that admission using its generation. Return all caller-held messages, loans, sealed records and receipts, and abort uncommitted drafts. If `Shutdown` returns `ErrDrainTimeout` while ownership is outstanding, retry it on the same owner after those returns. [Policy shutdown](policy.md#reservations-and-shutdown)
