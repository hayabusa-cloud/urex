# Algebraic Effects

An operation signature names a request. A handler interprets a visible operation or forwards it. `kont.Reify` exposes a computation as an expression. `kont.StepExpr` then yields a result or the pending operation and continuation.

In `EffHandler` the ambient `ConnContext.Conn` supplies authority for `SendDataOp`, `RecvDataOp`, and `CloseConnOp`. An operation that acquires a new connection, such as `DialOp` or `AcceptConnOp`, needs a different interpreter. [Connection effect bridge](../guide/code-rules.md#effect-bridge)

## Sources

- Plotkin and Power, ["Algebraic Operations and Generic Effects"](https://doi.org/10.1023/A:1023064908962).
- Plotkin and Pretnar, ["Handling Algebraic Effects"](https://arxiv.org/abs/1312.1399).
- Bauer and Pretnar, ["An Effect System for Algebraic Effects and Handlers"](https://arxiv.org/abs/1306.6316).
- Leijen, ["Type Directed Compilation of Row-Typed Algebraic Effects"](https://www.microsoft.com/en-us/research/wp-content/uploads/2016/12/algeff.pdf).
- [Connection operations](../../effects.go) and their [interpreter](../../effhandler.go).
