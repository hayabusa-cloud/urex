# Upgrading from urex v0.2.9

## Check HTTP/3 writes first

If your application uses [zh3](https://code.hybscloud.com/zh3), upgrade it to a version that handles writes without an explicit grant before upgrading urex. With `zh3 v0.1.1`, an ordinary write can panic when the application selects `cove v0.3.0`. Wait for the writer fix if your application still needs that version of zh3.

## Use one module for spatial interest

The [interest packages](../interest/README.md) now ship with `code.hybscloud.com/urex`. Keep your Go imports. If you required the separate module, drop that requirement when upgrading to a release that includes these packages.

```sh
go mod edit -droprequire=code.hybscloud.com/urex/interest
go get code.hybscloud.com/urex
go mod tidy
```

Remove any separate workspace entry or replacement for the old module. If Go still reports an ambiguous import, use `go mod graph` to find dependencies that still require it and upgrade those too.

## Choose the receive buffer owner

Use `urex.PerformRecv(conn)` or `urex.RecvBind(conn, f)` for connection effects. Remove the buffer argument and any `RecvDataOp.Buf` initializer. The handler supplies the bytes when it resumes the effect.

For repeated receives, configure a provided buffer ring and subscribe with `urex.ReceiveMultiShotOp{FD: fd}`. Remove the `Buf` field even if it was nil. For a single receive into caller-owned storage, use `urex.ReceiveOp{FD: fd, Buf: dst}`.

## Keep the peer endpoint

Replace `urex.Session` with the `urex.Conn` and `*sess.Endpoint` passed to your protocol factory. Keep that exact pair for `WakeSession` and retire it on disconnect. A later connection can reuse the same descriptor. [Session example](../example_test.go)

## Compare runtime snapshots

Rename `urex.ExtendsRuntimeWorld(before, after)` to `urex.RuntimeWorldExtends(before, after)`. The relation is the one used by `urex.RuntimeWorldPreorder()`.

## Choose an explicit connection guard

Omit optional effect and session guards to leave the handler unrestricted. For an unconditional rule, pass `cove.True[urex.ConnContext]()` or use `expr.True[urex.ConnContext]()` from `code.hybscloud.com/cove/expr`. A nil check or unset expression now panics at setup in `RequireConn`, `CheckConn`, `GuardConn`, `RequireConnExpr` and `CheckConnExpr`.

The expression constructors now return the same [rule and checked value types](../connctx.go) as their predicate counterparts. `ConnReqExpr` is an alias for `expr.Req[urex.ConnContext]`.

| Previous name | Use now |
| --- | --- |
| `ConnRuleExpr` | `ConnRule` |
| `CheckedConnExpr` | `CheckedConn` |
| `GuardedConnExpr` | `GuardedConn` |
| `GuardConnExpr` | `GuardConn` |
| `GuardExprMiddleware` | `GuardMiddleware` |

Check the handler returned by `HandlerTree.SearchGuarded` before evaluating its guard. A miss returns a nil handler and an unset guard. An unguarded match returns an explicit true guard. In the separate [dispatch package](../dispatch/), registering an unset requirement makes `Build` return `dispatch.ErrRoutes`.
