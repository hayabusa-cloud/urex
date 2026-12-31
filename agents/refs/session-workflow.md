# Session Workflow

Sources: session-type literature and `code.hybscloud.com/sess` public API.

The endpoint pair carries sends, receives, choices, offers and closure over a bounded local transport. The caller serializes use of each endpoint, checks that the peer follows the dual protocol and enforces terminal behavior after `Close`. The transport returns success or `wouldBlock`.

`SessionMiddleware` and `SessionHandler` run peer operations and [local reads and transitions](../../session_observation.go). Local reads and transitions leave the endpoint queues untouched. A transition updates owner state only if the original role is live when the decision returns permission. The role then resumes with the approved observation.

After a peer send or a history update, the owner can [wake the role](../guide/compile-to-go.md#session-recipe) without waiting for socket traffic. The application supplies the codec and the mapping between session values and socket bytes.

`sess` does not expose a protocol AST or duality checker, and it does not police post-`Close` use. `iox.ErrMore` is outside its transport domain.
