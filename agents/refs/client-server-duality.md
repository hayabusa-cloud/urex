# Client-Server Duality

Sources: session-type duality and the operation polarity exposed by the `sess` public surface.

```text
dual(Send[T]; P)       = Recv[T]; dual(P)
dual(Recv[T]; P)       = Send[T]; dual(P)
dual(Select{l:P_l})    = Offer{l:dual(P_l)}
dual(Offer{l:P_l})     = Select{l:dual(P_l)}
dual(Close)            = Close
dual(End)              = End
dual(X)                = X
dual(mu X. P)          = mu X. dual(P)
```

These equations apply to well-formed session terms. Duality is involutive up to alpha-renaming and guarded recursive unfolding, not raw syntactic equality. This is an abstract protocol law, not a runtime check performed by `sess` or `urex`. The current `sess` surface has no protocol AST or duality checker; duality, recursive scope/guardedness/contractivity, and post-`Close` terminality remain caller responsibilities.

Normalize the server protocol and check `wf_rec` if it is recursive. Derive the dual endpoint protocol before translating it to client code.

The normal form and its duality evidence must therefore be explicit inputs to client generation.
