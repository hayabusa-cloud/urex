# A request with two names

Claim a fresh session for an authenticated player. The player can ask for a seat with code `0x2101` or path `/match/fill`. Both select the same guarded handler. The owner calls `Lobby.Decide` once per admitted attempt. Retain the result until the binding takes it or the path ends. Only a matching decision advances the client.

| Code | Path | Argument |
|---|---|---|
| 0x2101 | /match/fill | Pool number |
| 0x2102 | /match/join | Room incarnation |
| 0x2103 | /match/leave | Exact membership |
| 0x2104 | /match/status | None |

[The in-memory exchange](protocol_test.go) loses a reply and retries under the other spelling. Two sessions can use sequence one on the same carrier. One wins the last seat. The other gets the same refusal on replay even if capacity changes. A fresh sequence asks a new question. Retirement releases the claim and its one-row ledger.

Pass a decoded reply to `Pending.Step` just like a direct decision. It checks the session, sequence and requested operation. A successful join must name the exact room incarnation. A successful fill can name any room in the requested pool. Keep the original request pending until a matching decision arrives or the session ends.

[The codec](codec.go) uses big-endian integers. A request starts with an eight-byte sequence and a one-byte name length. Zero selects a two-byte code. Otherwise that many literal path bytes precede the argument. Bind each request to a live session outside the codec. Authenticate the binding and authorize replies at the point of release.

Pool numbers and slots take four bytes each. Generations take eight. A session carries a slot and generation. A room carries a pool, slot and generation. A membership carries the session, room, seat slot and seat generation in that order.

Each 62-byte reply carries the session, sequence, one-byte result, one-byte decision flag and membership. The flag is one for a decision and zero otherwise. Sequence zero identifies a claim response. An absent membership occupies 40 zero bytes. [Wire examples](protocol_test.go)

## Measure dispatch

[Build](../../dispatch/benchmark_test.go) compiles the same 1,024 actions with a code and a path each. Compare no reservations, one shared prefix per spelling, and a separate reservation for every name. The timed loop starts after declaration. `BenchmarkDispatch` measures lookup on a built table and includes a direct handler call as a baseline.

```sh
GOWORK=off go test ./dispatch -run '^$' -bench '^(BenchmarkBuild|BenchmarkDispatch)$' -benchmem -cpu=1 -benchtime=200ms -count=10
```

## Measure placement

From the repository root on a supported Linux host, run

```sh
GOWORK=off go test ./lobby -run '^$' -bench '^(BenchmarkDecision|BenchmarkLastGrant)$' -benchmem -cpu=1 -benchtime=200ms -count=10
```

Each [cycle](../../lobby/benchmark_test.go) fills one seat, replays the request and leaves. `Decision` starts with eight empty rooms of four seats. `LastGrant` leaves seat 15 free in each of 64 rooms and admits the player only to the last room. Compare the same workload across builds. The timed loop excludes setup and network delivery.
