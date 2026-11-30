# Generate a client formal system

Start with the normalized server protocol and the client runtime's capabilities. Assign codecs and message meaning to the protocol. Each runtime owns its own descriptors, timers, buffers, and scheduling. [Client projection](../guide/client-duality.md)

1. Pair each send with a receive, each selection with an offer, and each close with its peer's close. For effectful actions, state whether the server performs them, the client performs them, or both observe them. [Duality equations](../refs/client-server-duality.md)
2. Check `wf_rec` on both terms. Distinguish unbound variables, unguarded recursion, and noncontractive terms. Show that taking the dual twice recovers the source up to alpha-renaming and guarded unfolding. Name the derivation or checker that establishes this. [Recursion rules](../formal/guardedness-contractivity.md)
3. Give the client judgment. Its `sess` transport admits `ok` and `wouldBlock`. An outer stream can supply the live frontier for `errMore`.

   ```text
   Gamma_client | Theta_client |- e_client : tau
     | Delta_client -> Theta_client'
     ; chi_client ; (Sigma_client_0 => Sigma_client_1)
     ; Mu_client ; Phi_client ; Pi_client

   Obs_client[P,E] = P_client x Ctrl_client[E]
   ```

Use the protocol, its dual, effect polarities, and target assumptions as the inputs to [client compilation](compile-client-code.md).
