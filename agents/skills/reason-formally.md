# Reason formally

Start with a lifted operation and the claim to prove. Select the smallest [model rule](../formal/INDEX.md#dependency-directed-reading) that decides it.

1. Reduce each outcome the API admits. For one-shot `wouldBlock`, track the retained work and the token of any accepted resubmission. For a stream, `More` determines route liveness. An event can carry an error on a live route. [Outcome rules](../formal/reduction.md#outcome-reduction)
2. Trace who supplies the observation, who owns the resource after the step, and which temporal assumption permits progress. A `RuntimeWorld` snapshot supplies no scheduling or release authority. [Runner and context](../formal/coeffects-runtime.md)
3. Apply the rule for the construct under review. For a shallow handler, follow the continuation after `next` and account for every branch that skips, repeats, or retains it. For a session, check duality and well-formed recursion. [Middleware](../formal/middleware.md#source-correspondence) · [Sessions](../formal/sessions-outcomes.md)

Give the reduced term and the premise that justifies each branch. For a failed claim, show the first transition that violates it.
