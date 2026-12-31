# Middleware Projection

`urex` middleware is an ordered host endomorphism algebra over runtime event handlers. Its affine, no-escape subset admits a shallow-handler correspondence only when every zero-call branch supplies a terminal continuation-discharge proof.

## Construction

`Apply(h, a, b)` evaluates `b(h)` before `a` wraps the result. The constructor values are fixed before the first call. `Chain` takes those values at declaration and repeats construction for each installation. State captured by a constructor or predicate stays live. This rule concerns serial setup. Event delegation and discharge have separate obligations.

## Carrier

```text
Middleware = Handler -> Handler
MiddlewareIdentity(h) = h
m.Left(n)(h) = m(n(h))
m.Right(o)(h) = o(m(h))

AffineMiddleware =
  {m |
    callsNext(m,event,next) <= 1
    /\ noEscape(next,m,event)
    /\ (callsNext(m,event,next) = 0
        -> zeroCallDischarge(m,event,next))}

zeroCallDischarge(m,event,next) =
  named_terminal_branch(m,event)
  /\ discard(sourceContinuation(next))
  /\ resourceCap(sourceContinuation(next)) = identity(empty_Theta)
  /\ sessionCap(sourceContinuation(next)) = identity(Sigma)

HostOnlyMiddleware = Middleware \ AffineMiddleware
MultiCallMiddleware subset HostOnlyMiddleware

MessageBoundaryMiddleware in MultiCallMiddleware
FramerMiddleware in MultiCallMiddleware
```

## Source Correspondence

```text
source_shallow_correspondence(m) iff
  m in AffineMiddleware

wrap_affine(next)(event) =
  body(event, next)

zero_call_path requires zeroCallDischarge(m,event,next)
one_call_path consumes_next_once
tail_after_next_runs_under(next)
tail_after_next_not_rewrapped_by_current_middleware

multi_call_source_projection requires
  explicit_duplication_proof(Theta,Sigma,continuation,token)
  /\ no_automatic_source_shallow_correspondence
```

Both framing middlewares may emit several downstream data events from one raw data event. They are valid host middleware, but the exported behavior does not by itself establish source shallow-handler correspondence.

## Effect write delivery

The runtime offers one completed logical send to the whole callback graph. For a connection-scoped effect, project that delivery onto ordered opportunities to resolve the original wait. A matching visit claims the receipt before evaluating the guard. Disconnect can also retire the wait. A branch that passes it over leaves it available to later branches. Root return discharges a remaining wait without resuming it.

[Written.exactly_one](../../proofs/Urex/SendReport.lean) counts one resolution across all visits and the final discharge. `same_future_iff` identifies the two distinguishable histories for a fixed receipt. Even with no visits left, a pending receipt and a spent one need different decisions. `cut_iff` permits ignoring later paths on a given branch observation exactly when every feasible history with that observation has already resolved the wait or has no subsequent match. An arbitrary fan-out can append a matching path after any number of misses.

The proof concerns the projected decisions. In [Go](../../runtime.go) the completed record supplies the owner, receipt and byte count before its storage can be reused. The [handler](../../effhandler.go) claims that result only during the synchronous callback for its connection. Discarding the original wait must preserve any successor installed by a callback. [Delivery tests](../../effhandler_internal_test.go)

## Lobby placement

[`RequireEffects` and `PreferEffects`](../../lobby/policy.go) start with all their clauses on each evaluation. `kont.HandleExpr` drives the expression. The handler advances past a clause before forwarding the operation or returning its answer. If clauses run out, `kont` discards the continuation. This denies a requirement or contributes the maximum price to a preference. At each operation the continuation must be free of resource and session obligations.

For one fixed operation whose reply is the result, `RequireOp` and `PreferOp` select the first matching clause during installation. Each clause matches a concrete operation type. Roster changes preserve that type, so [`bound_operation`](../../proofs/Urex/Placement.lean) allows the same selection for every history, even if two matching clauses disagree. Evaluate the reply in the current candidate context. Every `History` advances on each committed change, including histories the query never reaches.

For coherent replies, [`shallow_test_iff`](../../proofs/Urex/Placement.lean) characterizes any test that rejects the fallback. The fully answered result must pass and its realized operation types must occur in order among the clauses. Admission and strict price improvement both satisfy this law.

The `cove.View` for `Policy.Cost` keeps the candidate fixed. A contribution below the ceiling passes the difference downstream. Reaching the ceiling ends that chain. [`limited_ranked`](../../proofs/Urex/Placement.lean) preserves the winner and saturated price. A first grant with no remaining competitor needs only its identity.

## Guard order and connection lifetime

At a fixed context snapshot, each registered guard has three outcomes. Refusal ends the path with its diagnostic. Approval after retirement ends it silently. Only approval on the original live admission permits the next guard or handler. Grouping preserves this order when the check includes the return to the runtime. A stand-alone `SearchGuarded` expression supplies the Boolean conjunction.

[Handoff.least_observation](../../proofs/Urex/Room.lean) characterizes which successful returns require a lifetime observation. [TestGuardReturnStopsAtClose](../../handler_internal_test.go) compares separate layers, a rule list and an inherited guard path.

## Layer Invariants

Keep outcome classification with `iox`, suspension with `kont`, contextual meaning with `cove` and submission and polling with the runner. A middleware wrapper borrows runtime data for one call. Bound any per-connection copies, require positive admission capacity, limit the delegated slice’s capacity to the message length, and expose runtime-aware children for binding.

Classify the wrapper by how it uses `next`. The shallow correspondence requires at most one call, no escape and discharge of the continuation on each zero-call branch. A wrapper that invokes `next` more than once needs a separate proof that its authority can be duplicated.

`ServeMux` and `CombineHandlers` deliver an ordered list of callbacks. A live event authorizes the first callback. For accept, connect, data and written events, each further callback requires the original admission to remain live. On a serialized owner this takes one decision per gap, including across nested groups. [Fanout.minimum and Fanout.regroup](../../proofs/Urex/Room.lean) characterize the minimum and its composition. Runtime work following the event, such as receive rearming, has its own preconditions.

Synchronous guards, code extraction and message delivery can borrow the send state once. At a callback return, retirement or a changed endpoint generation ends the borrow. This also governs closing after a diagnostic and publishing a buffered suffix. [Borrow.exists_iff and Borrow.alive_iff](../../proofs/Urex/Room.lean) characterize when a slot can answer these checks and when its liveness bit alone suffices. A retained suspension or receipt has its own identity checks across turns.

When message and suffix bytes share backing storage, downstream delegation must satisfy `len(message_view) = cap(message_view)` so host writes during the call cannot alter undispatched input.

## Graph Ownership and State Retirement

```text
admitGraph(G,r) requires
  finite(G) /\ stable_during_walk(G)
  /\ every_runtime_aware_owner_in(G) in {unbound, r}
  /\ for each v in G,
       (custom_binder(v) \/ custom_finalizer(v) \/ provides_children(v))
       -> stable_non_nil_pointer(v)
rejectGraph(G,r) -> bindings_unchanged /\ registrations_unchanged
bind(h,r) -> lifetime_owner(h)=r

beginClose(r,c,a)
  -> invoke_each_reachable_ConnFinalizer_once(c)
  -> optional_disconnect_delivery(c)
  -> post_disconnect_cleanup(c)
  -> settle_inflight_targets(c)
  -> close_fd(c)
  -> permit_admission(c,b)

retired_copied_state(c,a) cannot_contribute_to observations(c,b)
finalize_copied_state != release_kernel_request_backing
```

Let `D` remove the retired entry. Repeating `D` anywhere among callbacks preserves every finite trace's final state exactly when `D` is idempotent and each callback maps fixed points of `D` to fixed points. For a descriptor key, this means each callback must leave an absent entry absent. If callbacks can restore any value there, only the identity is safe as a later operation on that key. [Cleanup proofs](../../proofs/Urex/Room.lean)

For a single accept, two histories give identical future initialization decisions iff they agree on visited paths and on which unvisited paths share a collection. A one- or two-visit suffix distinguishes any failure. [`Accept.future_iff` and `Accept.sharing_iff`](../../proofs/Urex/Room.lean) apply to arbitrary visit sequences.

[Tracking](../../tracking.go) binds one visit set per runtime and collection. `Accept.marked_exact_iff` covers interleaved visits to different connections in that set. One installation retires each connection's mark and membership. A handler may remove a row between visits, so row presence cannot recover the decision. [Shared paths and independent owners](../../runtime_bind_internal_test.go)

An earlier `OnClose` observer can [publish a new participant](../../middleware_lifecycle_test.go) on the same descriptor. Registration transfers cleanup to the runtime. The built-in tracking, limit, idle and framing layers forward subsequent notifications without repeating the deletion. A constructor argument alone grants runtime access and leaves standalone cleanup in place.

An entry can be removed after publication only when no possible continuation of the observed history still reads it. [`Delivery.retention_iff`](../../proofs/Urex/Room.lean) gives the exact condition for preserving all reads when removal is irreversible. At a wrapper return, an enclosing observer or a later branch can still read the entry. The runtime sees the end of the entire delivery. It registers the [shared map](../../connctx.go) once and removes the entry there. Each wrapper uses the entry published by the first delivered accept in that admission.

Either child interface makes a node a provider, including a method promoted through embedding. Even an empty provider needs a key because appending a [subscriber](../../runtime_bind_public_test.go) can close a cycle. [Validation](../../runtime_bind.go) marks each provider by dynamic type and address before visiting its children. A fresh, successful walk visits the root once plus one occurrence for each edge in both child lists of each reachable provider. Repeated keys stop descent. Value leaves need no mark.

Every path that exposes a mux or dispatcher through child traversal must also expose its owner. Go can promote the traversal while hiding a separate binding method. The traversal therefore leads to a node keyed by the container receiver. That node owns the binding and exposes the children. Two wrappers around the same receiver keep their individual registrations and share this node.

A value can retain a delegated event method even when only its pointer exposes the children needed for that event. For a nonpointer value of type `T`, inspect the method set of `*T` for either child interface, the public binding hook and the finalizer. Any such role requires the original pointer. This includes [named slices with value callbacks](../../mux_registration_test.go). A binding hook also requires an owner query.

Passing a struct by value must preserve its built-in runtime binding, driver and datagram host. A value subscriber can still expose a service by embedding its original pointer. Inspection compares method sets without binding a temporary copy.

An owner query distinguishes three cases. A missing receiver or missing owner slot is invalid. An initialized, empty slot is available. An owned receiver can only join another path in its existing runtime. A promoted method must first reach its receiver through every embedded field. A nil intermediate pointer prevents that step. [Built-in inspection](../../runtime_bind.go) rejects the path before binding.

For fixed graphs of ordinary owner slots, compare a claim on one graph followed by a check on another. Agreement for every such pair implies agreement on every finite sequence of ownership decisions. This relies on permanent claims. [Ownership.pairs_iff](../../proofs/Urex/Registration.lean) takes the slots as inputs. A caller must still expose the dependencies of each callback, and a late service registration must use an existing service.

The first error also depends on inspection order. Check a service's owner before rejecting an unscheduled service. A foreign child earlier in the graph can then determine the error. For fixed inspections starting with no claims, a difference requires at most the final call, one conflicting publication and their constructors. [The four-call bound](../../proofs/README.md#handler-registration) concerns serialized decisions. [The two child orders](../../mux_registration_test.go) exercise the bound through a live mux.

Copying a mux saves the same prefix of each callback list and the child list. A successful registration appends one occurrence to each affected list. All lists share one revision because they project the same registration history. If every list is full, each append must grow, so the mux needs no shared revision until a list acquires spare capacity. Only one writer may extend a revision in place. An older copy limits every list to its visible length before any append, so growth cannot replace a published occurrence. Rejection leaves the revision unchanged. The [registration proof](../../proofs/Urex/Registration.lean) relates each projected prefix to the history. Shared child pointers still denote the same owners.

Assignment shares the backing arrays. A saved prefix can keep a later entry alive through a spare cell even though delivery never reaches it. [Clone](../../serve_mux.go) copies the visible entries into separate arrays and limits each capacity to its length. This gives a new base with an empty suffix, the full-list case above. Both forms share the existing handler instances, captures and runtime binding.

The final inspection records new registrations in first-visit order, before descending into each node's children. All caller binding hooks run in that order before internal bindings, finalizers and pointer marks are installed. A hook panic can leave caller writes in place. [Inspection and binding order](../../runtime_bind_public_test.go)

Late inspection stops at a pointer installed by this runtime. Every pointer reachable through it is already installed. Custom dependencies stay fixed, and a bound mux installs each new child before publishing the edge. The [walk projection](../../proofs/README.md#handler-registration) preserves the order of new checks under this closure condition. A new path still contributes its callbacks.

For any one action, all visits requesting it must share a key and no other visit may have that key. The runtime keeps the pointer while it remembers the visit. If it kept only an address, a later receiver could reuse that address after a temporary mux copy disappears and miss its own binding. [Binding lifetime](../../runtime_bind_internal_test.go) · [Registration proofs](../../proofs/Urex/Room.lean)

A public finalizer registration belongs to the typed pointer exposing the hook. A wrapper that promotes the hook and its child can contribute two registrations calling the same method body. A [named child](../../docs/middleware/patterns.md#state-retirement) lets the child supply the only registration.

A guard and a context wrapper share the binding of their explicit map. Only the wrapper requests cleanup. The graph therefore exposes two types at the map address, one for binding and one for retirement. [Both registration orders](../../composition_ownership_test.go)

Each driver or datagram host contributes one service slot at its first occurrence. An embedded service and its middleware share that slot even when the enclosing handlers have different types. A bound mux can add paths to its own services while the service order stays fixed. Each handler still contributes its own bindings and children. [Service ownership](../../runtime_bind_internal_test.go) · [One step per round](../../driver_test.go)

A service has one stable receiver from construction. A copied runtime pointer cannot establish that the receiver is scheduled. Waking a driver must mark the receiver visited by the loop. All borrowers from a datagram pool must advance one free list and one generation per slot. Validate the constructor identity before binding either service. Sharing the original pointer preserves both properties.

`RuntimeBinder.BoundRuntime` reports the owner during graph inspection. `BindRuntime` records it after validation. A bound instance belongs to that runtime even after shutdown.

The initial check in [NewRuntime](../../runtime.go) excludes invalid inputs before any ring option runs. It reserves no bindings. An option may register a reader on another bound mux or construct a runtime that claims a provider. After the last option, every binding in the current graph, the policy and the selected native storage must still be available. Rejection preserves the bindings as the option left them. The constructor owns the idle ring until it returns a runtime. A panic from a custom hook propagates after ring cleanup. [Registration orders](../../composition_ownership_test.go)

Graph registration retains a typed-pointer set and a finalizer slice. Data dispatch needs no graph traversal. Finalizers own only their state and preserve active callback borrows. Both framers participate. Other protocols still require their declared events. Finalization does not synthesize accept, written, or tick delivery through `CodeDispatcher`.
