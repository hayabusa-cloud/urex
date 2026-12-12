# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | **简体中文** | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

`urex` 是在 Linux 上处理异步网络 I/O 的 Go 运行时。一个 goroutine 驱动 `io_uring` 事件循环，在操作完成时调用相应的处理器。一条连接上的写操作还未完成，事件循环也能处理另一条连接上读到的数据。

## TCP 回显服务

内置回显处理器会把收到的每段数据写回原连接。在 `func serve(ctx context.Context) error` 中使用 `NewEchoHandler(nil)`，`ListenAndServe` 就会将处理器绑定到它创建的运行时。

```go
echo := urex.NewEchoHandler(nil)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

运行完整程序，在另一个终端用 `nc 127.0.0.1 9000` 连接。输入 `hello` 并按回车，就能看到服务器发回的同一行。在服务端终端按 Ctrl+C 即可停止服务。[安装](#安装) · [完整程序](examples/echo/README.md#run-the-server)

## 从字节流到消息

在 TCP 上，一行数据可能要读好几次才能收齐，一次读取也可能包含好几行。要逐行计数并回显，请在示例程序中导入 `fmt`，再用下面的代码替换上面的 `return` 语句。

```go
var lines int
mux := new(urex.ServeMux)
mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
mux.Handle(echo)
handler := urex.Apply(mux, urex.MessageBoundaryMiddleware(urex.LineBoundary()))

err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
fmt.Printf("lines=%d\n", lines)
return err
```

`ServeMux` 实现了 `Handler` 接口，可以用 `Apply` 给它加上一层按行切分数据的 `Middleware`。即使分两次读到 `he` 和 `llo\n`，`ServeMux` 也会一次收到完整的 `hello\n`。它按注册顺序调用数据回调，先计数，再将同一行连同换行符交给回显处理器。

依次发送 `hello`、一个空行和 `bye`，每行以回车结束。收到三行回显后停止服务器，终端会显示 `lines=3`。[逐行计数的服务器](docs/middleware/README.md#count-and-echo-lines) · [转换为大写并回复](examples/request-reply/README.md) · [报文格式](docs/middleware/README.md#matching-the-wire-format)

`Framed` 使用 `framer.BinaryStream` 格式收发消息。前缀表示载荷长度，因此空消息也占一个字节（`0x00`）。如果协议自行规定编码格式，可以使用 `ByteStream`。两种传输都允许服务器在输入正常结束（EOF）后继续回复。[分帧通信示例](examples/native-framed/README.md) · [在 EOF 后回复](examples/guarded-runtime/README.md) · [字节流与数据报](docs/transports.md)

UDP 保留每个数据报的边界和发送方地址，即使载荷为空也是如此。[数据报示例](examples/README.md#observe-packet-boundaries)

## 缓冲区与重试

传给 `HandleData` 的输入切片只在本次回调期间有效。发送非空 TCP 数据时，`Runtime.Send` 会复制它接受的字节，调用返回后就可以复用自己的发送缓冲区。

| 返回值 | 接下来会发生什么 |
|---|---|
| `nil` | 运行时已将写操作排队或提交给内核。 |
| `iox.ErrWouldBlock` | 数据已进入运行时的队列。只要连接仍然打开，`Poll` 就会重试提交。再次发送这段数据可能导致重复写入。 |
| `ErrSendQueueFull` | 运行时在复制前就拒绝了这次发送。如果数据量不超过 `MaxPendingSendBytes`，可在本连接的 `HandleWritten` 回调后重试，并检查返回值。超过上限时应分段发送。 |

内置回显处理器会将 `ErrSendQueueFull` 报给 `HandleError`，并丢弃这段数据。如果要在自己的处理器中重试，请在 `HandleData` 返回前把数据复制到有容量上限的缓冲区。`HandleWritten` 表示本地写入已完成。要确认对端已经处理消息，需要由对端发回确认。

`Framed.TrySend` 仅在成功时接管已封存的 `Record`。对返回的 `Receipt` 调用 `Observe`，`Done` 表示本地发送结果（`Err`）已确定。`Written` 只统计载荷字节，在 `Released` 表示运行时已释放载荷数据块之前仍可能增加。两个标志均为真时，调用 `Receipt.Return` 归还记录槽位。即使发送失败且 `Written == 0`，对端也可能已经收到了一个空消息。[发送回执](docs/native.md#output) · [对端可能收到什么](examples/native-framed/README.md#what-the-receiver-can-see-after-a-failed-send)

<a name="design-principles"></a>

## 选择 I/O 接口

在 Proactor 模式中，先提交操作，稍后处理完成事件。选择接口时，需要考虑由谁驱动事件循环，以及代码如何接收结果。[Proactor 模式原文](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)

| 接口 | 适用场景 |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | 处理 TCP 连接、UDP 数据报和定时器。可以使用 `Run`，也可以自行调用 `Start` 和 `Poll`。运行时拥有已接受的套接字。回调应尽快返回。 |
| [`Backend`](agents/surfaces/backend.md) | 提交单次操作，按令牌匹配完成事件。在观察到目标操作完成前，保持普通 I/O 缓冲区有效。`AcceptOp` 或 `OpenAtOp` 成功后，返回的文件描述符由你移交或关闭。 |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | 单次操作完成时，由 `takt.Loop` 恢复挂起的计算。如需在 I/O 完成前调用 `Loop.Drain`，请记录 `LoopBackend.Submit` 返回的原生令牌，并保留各个缓冲区，直到收到对应操作的完成事件。 |
| [`StreamBackend`](agents/surfaces/stream.md) | 订阅一次，连续接收新连接或读取结果。即使是最后一个事件（`More == false`），也要检查 `HasValue`。接收结果的 `Value.HasBuffer` 为真时，即使发生错误，也能从结果中取得所选缓冲区的组号和 ID。每次成功接受连接后，都要移交或关闭相应的套接字。 |

与 AI 编程助手协作时，可以按任务查找所选接口的所有权规则和检查项。[任务索引](agents/INDEX.md) · [连接策略](docs/policy.md) · [按用途查找示例](examples/README.md)

## 从回调到协议

要依次接收、发送并关闭，可以给 `NewEffHandler` 传入一个函数，为服务器接受的每个连接返回一个 `kont.Eff`。在函数里用 `RecvBind` 取得收到的字节，再用 `SendThen` 安排写入完成后的关闭操作。[回显一段数据后关闭连接](examples/effect-protocol/README.md)

以一个通过 TCP 查询内存中传感器读数的服务为例。客户端发送两字节的键，然后关闭写方向。如果还有第三个字节，请求就无效，因此服务端要等到输入 EOF 才查询。`ByteStream` 此时仍可发送回复。如果发送缓冲区暂时没有空位，重试时还要再次确认发送权限。

| 你要解决的问题 | 写法 |
|---|---|
| 判断键是否收齐 · [`tempo`](https://code.hybscloud.com/tempo) | 用 `tempo.Both` 同时跟踪键和 EOF。在 `OnData` 中用 `Step` 最多保留两个字节，并标记超长输入。在 `OnEnd` 中记录 `urex.Input` 的 EOF，再用 `Observe` 读取两项状态。 |
| 描述查询与回复 · [`sess`](https://code.hybscloud.com/sess) | 把请求处理方的 `sess.ExprSendThen` 与查询方的 `sess.ExprRecvBind` 配对。回复时，由查询方发送，处理方接收。`sess.RunExpr` 分别返回两个本地角色的结果。将请求处理方的结果交给负责写套接字的代码。 |
| 等待发送空间 · [`kont`](https://code.hybscloud.com/kont) | 用 `kont.ExprPerform` 描述如何写出已查到的值，再用 `takt.Step` 得到挂起的计算。如果 `ByteStream.Borrow` 返回 `iox.ErrWouldBlock`，就保留这个计算。下次尝试时可直接发送同一个值，无须重新查询。 |
| 按当前权限决定能否发送 · [`cove`](https://code.hybscloud.com/cove) | 每次尝试前，用 `Policy.Local` 读取端点当前的发送权限，再用 `cove.CheckSuspensionExpr` 检查待写操作。如果端点已失效或权限已撤销，就丢弃挂起的计算。 |

在驱动 `Runtime.Poll` 的 goroutine 上，将分派器和通过检查的挂起计算传给 `takt.AdvanceSuspension`。一旦 `ByteStream.TrySend` 接受记录，即使之后权限改变，也要继续保留回执。`Done` 和 `Released` 均为真后，调用 `Receipt.Return` 归还槽位。

### 运行查询服务

在应用模块内新建 `lookup` 目录，将带权限检查的 TCP 示例中的 `main.go` 和 `reply.go` 复制到该目录。在 `reply.go` 的包级作用域中加入下面的表和函数，再将 `prepareReply` 中定义 `worker` 的语句替换为 `worker := sess.ExprRecvBind(lookup)`。[服务端代码](examples/guarded-runtime/main.go) · [协议代码](examples/guarded-runtime/reply.go)

```go
var readings = map[[2]byte]byte{
	{0x07, 0x35}: 42,
	{0x07, 0x36}: 0,
}

func lookup(key [2]byte) kont.Expr[struct{}] {
	reply := [2]byte{1, 0}
	if value, ok := readings[key]; ok {
		reply = [2]byte{0, value}
	}
	return sess.ExprSendThen(reply, sess.ExprCloseDone(struct{}{}))
}
```

在 `lookup` 目录运行 `go run . -listen 127.0.0.1:9000` 启动服务。在另一个终端用 OpenBSD netcat 发送查询键并关闭客户端的写方向。[OpenBSD netcat 手册](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

命令发送查询键 `07 35`，输出 `00 2a`。状态字节 `00` 表示键存在，`2a` 是读数，即十进制的 42。每次查询前重新启动服务器。把第二个八进制转义序列改为 `\066`，即可查询键 `07 36`，得到 `00 00`（读数为零）。改为 `\067` 则查询键 `07 37`，得到 `01 00`（键不存在）。

如果键的长度有误，或重试前发送权限被撤销，客户端会直接读到 EOF，收不到回复。[重试与权限撤销](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait) · [使用 takt 驱动计算](examples/runner/README.md)

如果回复丢失，玩家可以换个名称重试同一请求。[dispatch](dispatch) 将操作码和路径映射到同一个动作，[lobby](lobby) 返回原来的决定。在这个示例中，只有玩家加入或离开房间时，[队友能看到的玩家](examples/testdata/roomview/README.md)才会变化。

## 安装

```sh
go get code.hybscloud.com/urex
```

使用 Go 1.27 或更高版本，以及启用了 `io_uring` 的 Linux 6.18 或更高版本。支持 amd64、arm64、riscv64 和 loong64。默认的 arm64 构建要求 FEAT_LSE2。生产构建和基准测试使用支持 `atomix` 内建函数的 Go 编译器，以便内联原子操作。[编译器发行版](https://github.com/hayabusa-cloud/go/releases)

每个默认配置的环需要 64 MiB 的可锁定内存。同一账户下运行分帧示例的两端时，共需 128 MiB。[基准测试配置与测量](docs/performance.md)

本项目的设计受到 [sox](https://code.hybscloud.com/sox) 的启发。

## 许可证

[MIT 许可证](LICENSE)。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
