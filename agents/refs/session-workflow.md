# Session Workflow

Sources: session-type literature and `code.hybscloud.com/sess` public API.

The endpoint pair carries sends, receives, choices, offers and closure over a bounded local transport. The caller serializes use of each endpoint, checks that the peer follows the dual protocol and enforces terminal behavior after `Close`. The transport returns success or `wouldBlock`.

`SessionMiddleware` advances a local endpoint workflow. The application supplies the codec and the mapping between session values and socket bytes.

`sess` does not expose a protocol AST or duality checker, and it does not police post-`Close` use. `iox.ErrMore` is outside its transport domain.
