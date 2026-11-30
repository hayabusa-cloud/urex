# Lift a formal system

Choose one concrete operation, subscription, callback, guard, or endpoint transition. Name its inputs, owner, and Go entry point. [Judgment and notation](../formal/overview.md#judgment)

1. Write the judgment. Fill every component, using an identity transition for an unchanged session frontier and an empty component only when that resource or effect is absent.

   ```text
   Gamma | Theta |- e @ urex : tau | Delta -> Theta'
     ; chi ; (Sigma_0 => Sigma_1) ; Mu ; Phi ; Pi

   Obs[P,E] = P x Ctrl[E]
   ```

2. Trace how the owner obtains the observation. A runtime snapshot supplies context and observed state. The runner supplies the completion and its identity.

   ```text
   CQE(user_data,res,flags)
     -> D_run(Mu) /\ D_route(readOnly(Theta),Phi,Pi)
     -> D_run materializes completion_frontier
     -> routeEvidence(D_run,D_route) -> R_out
     -> q_out -> Ctrl[E] -> Obs[P,E] -> merge^Pi
   RuntimeWorld(snapshot) -> chi /\ P_runtime_world
   P_runtime_world x Ctrl[E] -> Obs[P_runtime_world,E]
   SuspensionView -> chi
   EndpointWorkflow -> (Sigma_0 => Sigma_1)
   ```

3. For each admitted outcome, show which fd, buffer, token, route, endpoint, timer, or suspension changes hands. A one-shot `wouldBlock` can retire the old token. A stream needs a live route for `errMore`. A `fail(error)` releases authority only under `terminalPolicy(route,error,Pi,Phi)`. `StreamCompletion.EventErr` belongs to the event payload.
4. State the service and release assumptions. For recursive protocols check scope, guardedness, and contractivity. The `sess` transport admits only `ok` and `wouldBlock`. [Retirement rules](../formal/reduction.md#resource-retirement-reduction) · [Recursive sessions](../formal/guardedness-contractivity.md)

The result is the judgment, its ownership transitions, and the evidence for each transition.
