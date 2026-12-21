# Dispatch a room request

Two players ask for the last seat. One gets the seat and the other gets `PoolFull`. Both replies are lost. An authorized retry recovers the original decision, even if the seat has since opened up.

The [room protocol](protocol.go) gives the lobby owner a `lobby.Request` containing the operation, sequence and argument. The decoder resolves the name before the owner sees the request. The application chooses how to frame and deliver messages.

## Name an action

To accept `Fill` by code alone, build one table per owner with `dispatch.Limits{}`. This is the body of a function returning `(*match.Protocol, error)`. The caller supplies the session and grant in `match.Access`.

```go
routes := dispatch.New[match.Access, match.Body, lobby.Request](dispatch.Limits{})
routes.Require(cove.ExprAtom(func(a match.Access) bool {
	return a.Session.Generation != 0 && a.Allowed
}))
fill := func(v cove.View[match.Access, match.Body]) lobby.Request {
	return lobby.Request{Op: lobby.Fill, Sequence: v.Value.Sequence, Pool: v.Value.Pool}
}
routes.Action(fill, dispatch.Code(0x2101))
return routes.Build()
```

To use a path alone, set `dispatch.Limits{PathBytes: 24, Depth: 2}` and replace the code with `dispatch.Path("/match/fill")`. To make the names interchangeable, keep those limits and register both at once.

```go
routes.Action(fill, dispatch.Code(0x2101), dispatch.Path("/match/fill"))
```

`Require` checks the current access grant. For a rule that also needs the decoded body, use `RequireView`. Both run after exact name lookup and before middleware. A failed check returns `dispatch.Denied`.

One `Action` call gives all its names the same guards and middleware instances. Separate calls build separate chains, even with the same handler. [Move once by either name](../../dispatch/example_test.go)

## Choosing a room

`lobby.New` fills the fullest eligible open room first. To prefer the least occupied room instead, install [placement middleware](../../lobby/policy.go) when you create the lobby.

```go
quiet := lobby.Prefer(func(c lobby.Candidate) uint64 { return uint64(c.Occupied) })
l, err := lobby.NewWithPolicy(5, []lobby.Pool{{Rooms: 3, Seats: 3}}, quiet)
```

Use `Require` to filter candidates for an unseated player. `Join` checks just the requested room. `Fill` ranks eligible live rooms and considers creation only if none grants admission. The lowest total cost wins. Ties favor higher occupancy, then the lower slot. The lobby assigns the lowest available seat.

Install cheap preferences first. Suppose the best room costs 10 and another room already costs 10 before a latency lookup. Later costs can only increase that total, so `Fill` skips the lookup. If the first grant has no possible competitor, `Fill` skips all its costs. Put mandatory checks in `Require`.

If the policy asks one fixed question, use `RequireOp` or `PreferOp`. In the [latency example](../../lobby/example_test.go), `PreferOp` selects the first handler for `latency` at setup. Each time a room needs a price, that handler reads the room's round-trip time in microseconds from an application snapshot. Keep the snapshot stable during a decision.

Use `RequireEffects` or `PreferEffects` when the operation varies or one reply determines the next question. In the [invitation example](../../lobby/example_test.go), a [`kont.Expr[bool]`](https://code.hybscloud.com/kont) asks how many players are seated, then asks for an invitation only if someone is already seated. `History` answers from a [tempo](https://code.hybscloud.com/tempo) residual local to this lobby. `Handle` receives a [`cove.View`](https://code.hybscloud.com/cove) pairing the candidate with the invitation query. If your application already builds a [`kont.Eff[bool]`](https://code.hybscloud.com/kont), call [`kont.Reify`](https://code.hybscloud.com/kont) inside the check to capture a fresh continuation for each candidate.

An unanswered requirement denies the candidate. An unanswered preference contributes `math.MaxUint64`, so a room can still win when all prices are unknown.

Handlers are shallow. Each expression starts with its own clause list. Each operation searches forward from where the previous one was answered. Asking twice needs two matching clauses. Every committed roster change advances history, even if the expression was skipped. Retirement releases a seat and replay skips placement entirely.

Run the [examples](../../lobby/example_test.go) and [handler tests](../../lobby/policy_test.go) from the repository root on a supported Linux host.

```sh
GOWORK=off go test -timeout 120s ./lobby -run '^(Example(Policy|RequireEffects|PreferOp)|Test(PolicyOrder|PolicyHistory|BoundOperation|BoundHistory|ShallowPolicy|PreferenceCeiling|PreferEffects|PolicyUnits))$'
```

## Retry under another name

Claim a fresh session for each authenticated player. With `New`, pass the session and its current grant to `Decode` on every attempt. If checking the grant requires a callback, use `NewGuarded` with a [cove](https://code.hybscloud.com/cove) requirement. The [TCP example](../lobbytcp/server.go) passes the session and looks up permission only after the message and its exact name are valid.

Pass the request to `Lobby.Decide` only on `dispatch.Hit`. If a local write has to wait, keep the decision for delivery. A new attempt from the client goes through `Decode` again. Once authorized, an exact repeat of the last request in the same live session returns the saved decision and an empty `lobby.Change`.

In the [lost-reply test](protocol_test.go), players 7 and 8 both request the last seat in pool 0. Here is one way to choose the names for all six attempts.

| Player | Sequence | Name | Result |
|---|---|---|---|
| 7 | 1 | `0x2101` | Wins the seat. The reply is lost. |
| 8 | 1 | `0x2101` | Gets `PoolFull`. This reply is lost too. |
| 7 | 1 | `/match/fill` | Permission has been revoked. `dispatch.Denied` stops the retry before it reaches the lobby. |
| 7 | 1 | `/match/fill` | Permission is restored. The player recovers the same seat. The owner then retires this session, freeing the seat. |
| 8 | 1 | `/match/fill` | The original decision is still `PoolFull`. |
| 8 | 2 | `/match/fill` | A new request takes the free seat. |

The test runs all 64 combinations of names. Every run produces the same five decisions and one denial. `TestSingleNameReplay` checks the same exchange with only a code or only a path. [Run both tests](../README.md#admit-a-player-to-a-room)

### Match a reply to a request

Keep one request pending per session. For each decoded reply, update the client with `pending = pending.Step(reply)`. Advance the sequence only when `pending.Observe().Decided` is true. A refusal such as `PoolFull` counts as a decision. Discard pending state when the session ends.

The reply omits the operation. `Step` checks the session and sequence, then uses the pending request to interpret the result. A successful `Join` must name the exact room incarnation. A successful `Fill` can name any room in the requested pool.

In the test, [`sess.RunExpr`](https://code.hybscloud.com/sess) returns the decision to the client and the roster change to the owner. [`tempo.Both`](https://code.hybscloud.com/tempo) tracks the two pending requests. Delivering player 7’s reply leaves player 8 waiting, even though both used sequence 1.

## Wire format

[The codec](codec.go) uses big-endian integers. A request begins with an eight-byte sequence and a one-byte name length. Zero selects a two-byte code. A positive length specifies how many literal path bytes follow. The argument comes last. Authenticate the session binding outside the codec and authorize replies at delivery.

| Action | Code | Path | Argument | Bytes in argument |
|---|---|---|---|---:|
| `Fill` | `0x2101` | `/match/fill` | Pool number | 4 |
| `Join` | `0x2102` | `/match/join` | Room incarnation | 16 |
| `Leave` | `0x2103` | `/match/leave` | Exact membership | 40 |
| `Status` | `0x2104` | `/match/status` | None | 0 |

Four zero bytes select pool 0. Omitting those bytes makes a `Fill` request invalid. In the [admission test](protocol_test.go), a custom guard allows only pool 0. Requesting pool 1 by either name returns `dispatch.Denied` and leaves the allowance available for pool 0.

| `Decode` result | Example |
|---|---|
| `dispatch.Invalid` | The argument has the wrong size, a required generation or sequence is zero, or the table disallows paths and receives one. |
| `dispatch.Miss` | A well-formed name is absent from the table or the protocol. A shared table can accept `/match/x` through `Table.Apply` while the room protocol rejects it as unknown. |
| `dispatch.Denied` | The request is valid and the name resolves, but a guard rejects the caller or request. |
| `dispatch.Hit` | All guards pass and the middleware chain returns the original command. |

`Decode` checks the input before running the guard or middleware. It checks the returned command afterward. A chain that changes the command also produces `dispatch.Invalid`.

### Read a reply

Each [reply](protocol_test.go) occupies 62 bytes. The fields appear in this order.

| Field | Bytes | Meaning |
|---|---:|---|
| Session | 12 | Slot and generation |
| Sequence | 8 | Zero identifies a claim response |
| Result | 1 | Outcome of the attempt |
| Decision flag | 1 | One for a decision, zero otherwise |
| Membership | 40 | Session, room, seat slot and seat generation, or 40 zero bytes if absent |

Pool numbers and slots take four bytes each. Generations take eight. A room contains the pool, slot and generation in that order.

## Measure dispatch

From the repository root on a supported Linux host, compile once and collect two batches of five samples. The external timeout covers calibration and the benchmark loops. [Benchmark setup](../../docs/performance.md)

```sh
(
  set -e
  work=$(mktemp -d)
  GOWORK=off go test -timeout 120s -c -o "$work/dispatch.test" ./dispatch
  for batch in 1 2; do
    GOMAXPROCS=1 timeout --kill-after=5s 120s "$work/dispatch.test" \
      -test.run '^$' -test.bench . -test.benchmem \
      -test.cpu=1 -test.benchtime=200ms -test.count=5 -test.timeout=120s
  done
)
```

The [build benchmarks](../../dispatch/benchmark_test.go) measure compilation after declaration. `BenchmarkBuild` gives each of 1,024 actions a code and a path. Compare no reservations, shared prefixes and individual reservations. `BenchmarkBuildGroups` spreads 1,024 codes across 1, 32 or 1,024 groups. Each action inherits two requirements and one identity wrapper.

`BenchmarkBuildPaths` gives all 1,024 actions a path and the first 512 a code. In `ordered`, paths sort in slot order, just like the four paths in [this protocol](protocol.go). The table uses the path position directly. In `swapped`, exchanging the last two codes changes the order locally. The index stores four offsets, `[1, 2, 0, 1]`, for positions 509 through 512. Add the nearest offset to the zero-based path position to get the action slot. That takes 32 bytes of index data on a 64-bit target. The ranked layout would use 4,352 bytes for 512 targets and 16 mask/count pairs. Compare build time and allocations with the same names in both cases.

`BenchmarkBuildDepth` inserts 0, 32 or 1,024 empty groups between a shared code reservation and 1,024 siblings. Each sibling adds one guard to the root guard. Every action passes through the reservation owner, so `Build` needs no subtree intervals here. The siblings use 1,024 temporary scopes at every depth. Registration and group numbering happen before the timed loop.

`BenchmarkBuildInheritance` measures table construction. `BenchmarkGuards` measures calls to `Apply` that succeed, fail the grant check or fail the body check. Both use 1,024 codes split evenly between two branches, with one action per child. Every action needs a grant and a positive body. The builder constructs one wrapper per action in each layout.

| Layout | Grant and wrapper | Body check | Stored guard entries | Guard index bytes (64-bit) |
|---|---|---|---:|---:|
| `root` | Root | Root | 2 | 0 |
| `split` | Root | Each child | 1,025 | 0 |
| `paired` | Each branch | Each branch | 4 | 32 |
| `blocked` | Each branch | Each branch | 4 | 96 |
| `swapped` | Each branch | Each branch | 4 | 224 |
| `branches` | Each branch | Each child | 1,026 | 32 |
| `children` | Each child | Each child | 2,048 | 0 |

In `split` and `children` the action slot selects a row of one or two checks, respectively. Aliases use the same slot. Neither layout needs an index of guard spans, saving 16,384 bytes for 1,024 actions on a 64-bit target.

In `paired` even and odd slots select different branches. The low bit selects one of two 16-byte spans. In `blocked` the first 512 slots select one branch and the rest select the other. Reading bit 9 requires a 64-byte descriptor. In `swapped` exchanging codes 0 and 1 in `paired` breaks the pattern, so the builder also stores 128 bytes of packed keys.

In `branches` the low bit selects just the grant. If it passes, the slot selects the child's body check. Aliases repeat the checks with the current view. The index sizes count requested storage, excluding handlers, guard expressions, the table header and allocator rounding.

[`BenchmarkDispatch`](../../dispatch/lookup_test.go) compares `table` and `map` with the same probes, validation, permission check and handlers. Compare matching sizes and outcomes. The timed loop excludes setup and decoding.

| Case | What the probes exercise |
|---|---|
| `code` | With 16 names, each occupied page holds one code. At 512 names, each page holds low bytes 0 and 127 in a bitmap. At 32,768 names, every even code fits a stride-two window. |
| `path` | Hits and neighboring misses use paths of the form `/match/0000`. The `path/32768/invalid` case sets the high bit of the last byte. Both implementations check segment syntax after an unsuccessful search. |
| `split/1024` | Each action has one direct code and two aliases. Compare direct hits, alias hits and misses separately. |
| `paths/1024` | 512 direct paths and 512 aliases. An alias can refer to an action with a code or to an earlier path. |
| `swapped/1024/hit` | The same slot order as the `swapped` build above. Hit every path, including the four stored positions and both consecutive runs. |

[How the indexes assign slots](../../proofs/README.md#room-decisions)

## Measure placement

From the repository root on a supported Linux host, run

```sh
GOWORK=off go test ./lobby -run '^Test(PoolLayout|RoomFirst|CandidateTransitions|JoinChangesPreference|LastRoomGeneration|SeatIndex|SeatTreeBounds|ExhaustedSeatInLiveRoom|PolicyJoin|DecisionAllocs)$' -bench '^Benchmark(Decision|LastGrant|Policy|PreferredRoom|LastSeat)$' -benchmem -cpu=1 -benchtime=200ms -count=10 -timeout=120s
```

Each [cycle](../../lobby/benchmark_test.go) fills one seat, replays the request and leaves. The timed loop excludes setup and network delivery. Compare the same workload across builds.

- `Decision` starts with eight empty rooms of four seats.
- `LastGrant` leaves seat 15 free in each of 64 rooms. Occupancy ties, so the first 63 rooms refuse before the last one admits the player.
- `Policy` checks 64 prospective rooms. Only the first and last need the second price. The last wins. Compare plain functions (`direct`), prepared [kont](https://code.hybscloud.com/kont) expressions (`effect`) and the same operations bound at setup (`bound`). The `ms` prices of 2 and 1 represent the same delays as `us` prices of 2,000 and 1,000. Passing large integers through [`kont.Resumed`](https://code.hybscloud.com/kont) can allocate. Binding keeps the reply typed. Compare `B/op` and `allocs/op` as well as time.
- `PreferredRoom` gives each of 1, 64 or 4,096 rooms three seats. The last room has two occupants and all others have one. Only the last room admits this player. It comes first in [preference order](../../proofs/README.md#room-decisions), so one eligibility check suffices. Filling and leaving also remove and reinsert the winner in the index.
- `LastSeat` keeps only the highest seat free in a single room. At 32 seats the [seat index](../../proofs/README.md#room-decisions) reads one word to find it. At 1,024, 32,768 and 32,769 seats it reads two. In the two largest rooms, lower seats can be a level deeper.
