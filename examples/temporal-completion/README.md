# Observe a timeout and its cancellation

The program submits a timeout and immediately asks the kernel to cancel it. Once both requests are accepted, each has a token and will produce its own completion. Seeing the cancellation first still leaves the timeout to observe.

Run the example from the repository root on supported Linux.

```sh
go run ./examples/temporal-completion
```

The owner tracks one flag per token. The intermediate state depends on which completion arrives first.

| Completion consumed | Timeout observed | Cancel observed |
|---|---|---|
| Timeout first | `true` | `false` |
| Cancel first | `false` | `true` |
| Both, in either order | `true` | `true` |

[`tempo.Both`](https://code.hybscloud.com/tempo) tracks both observations over the same stream of completions. The program prints `drained: {true true}` after consuming them both. The numeric results explain how the race ended. For example, the timeout can report `-ECANCELED` when cancellation wins or `-ETIME` when it expires first.

If cancellation is refused at submission, only the timeout has to settle before the owner stops the ring. [Example source](main.go) · [Tests for both orders](main_test.go) · [Backend polling contract](../../backend.go)
