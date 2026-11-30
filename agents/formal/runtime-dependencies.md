# Runtime Dependencies Projection

`urex` depends on the stack surfaces below for formal meaning.

## Dependency Roles

| Package | Local role |
|---------|------------|
| `iox` | Outcome classification and nonblocking control vocabulary |
| `kont` | Effects, continuations, Reify/Reflect, Expr stepping |
| `cove` | Context, requirements, views, suspension observation, Kripke checks |
| `takt` | Abstract proactor backend and route-indexed execution model |
| `sess` | Session endpoint workflow substrate |
| `tempo` | Pure `Step` and `Observe` on event histories. The policy slot holds lifecycle state and resource authority. The [completion example](../../examples/temporal-completion/main.go) tracks target and cancel in separate residuals. |
| `uring` | SQE/CQE and `io_uring` user_data substrate |
| `sock` | Socket address and fd construction surface |
| `iofd` | File descriptor lifecycle |
| `iobuf` | Buffer ownership and pool surfaces |
| `spin` | Bounded idle pauses and sharded synchronization for `Participants` |
| `framer` | Optional stream framing and the native incremental BinaryStream codec |
| `zcall` | Syscall boundary below `uring`, `sock`, and `iofd` |

## Law

The listed packages supply the vocabulary and interfaces. `urex` owns the concrete runtime policy. For example, the owner supplies events to `tempo` and holds the resources while their remaining obligations change.
