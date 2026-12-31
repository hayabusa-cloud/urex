# Compose contracts

Select an [execution surface](surfaces/INDEX.md) first. Add a protocol, computation, or guard when the application needs it. These layers can run on the same owner.

| Role | Use | Preserve |
|------|-----|----------|
| `kont` | Explicit computation, effects and suspension | Operation identity, affine resumption and outstanding I/O ownership |
| `cove` | Context and requirements | Ambient context versus focus; recheck changing requirements at their declared frontier |
| `tempo` | What remains due after observed events | The owner supplies the events and keeps the actual resource handles. `Both` feeds the same event to two residuals. |
| `sess` | Endpoint workflows | Explicit duality, scoped/guarded recursion and endpoint ownership |
| `iox` | Nonblocking outcomes | Check which side owns the data before retrying a write. |
| `takt` | Abstract execution contracts | Token correlation, polling and independent stream-result/frontier evidence |
| `urex` | Concrete execution and resource lifetime | Selected surface's admission, completion, waiting and retirement contracts |

Evaluate a changing guard when its protected action runs. After disposing of a suspension, the owner still services any accepted I/O. `sess.Send` and `sess.Recv` exchange values between endpoints. The protocol must map them to socket bytes. Started on accept, `EffHandler` and `EffMiddleware` interpret send, receive, close, and `ThrowProtocol` on the ambient connection. Dial and accept require acquisition authority.

In the [guarded TCP reply](../examples/guarded-runtime/README.md#follow-one-reply), `tempo.Both` combines the request length and input EOF. Two local `sess` roles compute the answer once. A `kont` suspension keeps the write pending while `ByteStream.Borrow` reports `iox.ErrWouldBlock`. Each attempt uses a fresh `cove` check before `takt.AdvanceSuspension` dispatches the write. A successful `TrySend` gives the owner a receipt to observe and return. [Retry a write](skills/retry-a-write.md)

The [native workflow emitter](../examples/workflow/README.md) accepts a finite set of Inbox and Framed operations. Arbitrary `kont` closures and `sess` protocols require their own interpreters. The generated program counter selects the cleanup call because all paths reaching an instruction agree on which kind of handle the frame owns. `Step` checks eligibility before ordinary work and continues mandatory cleanup after eligibility ends. A receipt return still checks current provider readiness. [Workflow contract](../spec/workflow.md)

In the [room exchange](../examples/match/protocol_test.go), a code or a path suffices. Aliases share an action's middleware instance. Check the [wire vocabulary](../examples/match/codec.go) before entering the chain. An extra table alias can otherwise spend an allowance. The [TCP binding](../examples/lobbytcp/server.go) checks the live grant as a `cove` requirement after validation and exact lookup, before coalescing even an identical retry.

On a hit, submit the command once outside that chain. The two `sess` endpoints exchange it and its decision through `kont` expressions. `tempo.Both` lets each player recognize its own reply. The [origin](../lobby/bridge/origin.go) coalesces identical pending requests and the lobby replays a settled decision by session, sequence and command.

Install [placement middleware](../examples/match/README.md#choosing-a-room) once per lobby owner. `Require` filters rooms and `Prefer` adds costs. Bind one fixed operation with `RequireOp` or `PreferOp`. Use `RequireEffects` or `PreferEffects` for a program that can ask further questions. Each match resumes once under the remaining clauses. Keep queries pure, bounded and free of loans or session obligations. They can be skipped or discarded. Forward each committed `Change` once, including retirement, so `History` sees the same roster as the owner. A replay skips the policy.

The [room comparison](../examples/roomview/README.md#comparing-two-views-at-one-revision) takes one sample per seat at the requested world revision. A missed revision is a reply to the client. A revoked grant aborts the pending read. For [framed delivery](../interest/README.md#checking-permission-before-each-frame), check each fragment before admission and settle every accepted receipt even if permission changes.

## Ordered Middleware

```text
Apply(h, a, b) = a(b(h))
a.Left(b)(h) = a(b(h))
a.Right(b)(h) = b(a(h))
```

The first wrapper is outermost: preserve entry order, reverse return order and root-to-leaf HandlerTree accumulation. `ServeMux`/`CombineHandlers` broadcast and AND timer results. Finish registration before dispatch; place `WithConnContext` upstream of dependent guards on accepted connections. It installs context on accept. Outbound data without an entry passes the expression guard. Use a policy at `DeliveryFrontier` when both directions require admission.

Go Middleware allows suppression, repeated delegation and retained closures. [Source shallow-handler correspondence](formal/middleware.md) requires a proved affine, no-escape subset with terminal discharge on every zero-call branch. Framing's multiple deliveries per event have no automatic affine correspondence.

Resolve fixed wrapping and dispatch before serving where justified. Interface calls and dynamic guards remain costs. Specialization must preserve order, context checks, callback reentry and ownership.

## State Across Events

Own data retained beyond HandleData or across suspension; bound framing and effect-input queues. Limit message capacity to length when storage also holds an undispatched suffix. Direct delivery to a waiting effect continuation can still copy.

Expose runtime-aware children through `RuntimeChildrenProvider`. Binders have one lifetime owner; custom containers, binders and finalizers need stable non-nil pointer identity. Rejected admission preserves existing ownership. Graph-reachable `ConnFinalizer` retires copied state despite suppressed events; preserve Disconnect-visible ConnContext until delegation ends. See [binding and finalization](guide/code-rules.md#handlertree-and-codedispatcher).

Serialize ReadPool use; borrow buffers until Release. Participants protects membership, not returned-value mutation; ForEach must not reenter the collection. See [state collections](guide/code-rules.md#state-collections).

For a protocol over these layers, follow the [protocol recipe](recipes/protocol.md). For an existing wrapper, consult the [middleware catalog](../docs/middleware/README.md). Check a specialization against its [formal dependencies](formal/INDEX.md#dependency-directed-reading) and [verification cases](verify.md).
