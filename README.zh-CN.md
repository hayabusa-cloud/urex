# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

在 Linux 上用 Go 构建异步网络服务，执行异步文件 I/O。

[English](README.md) | **简体中文** | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

## 概述

`urex` 是一个 Go 语言库，基于 Linux 的 `io_uring` 构建 TCP 和 UDP 服务，也支持异步文件 I/O。

假设服务器按行接收命令。一个客户端的命令只发了一半，另一个正在等回复，第三个刚刚连上。一个 goroutine 就能同时服务这三个客户端。它运行 `Runtime` 的事件循环，向内核提交 I/O 操作，等操作完成后调用相应的处理函数。

从一个简单的回显处理器开始，让它把收到的字节原样发回。接着，用中间件将字节拼成完整的行，再为每条连接定义一个逐条响应命令的协议。整个过程都沿用同一个事件循环。

客户端可能分几次发来传感器的查询键，服务器等待发送回复时，读数也可能发生变化。在[读数查询服务](#运行查询服务)中，服务器用 [tempo](https://code.hybscloud.com/tempo) 判断请求是否收齐，收齐后只查询一次读数。如果写入需要等待，[kont](https://code.hybscloud.com/kont) 会保留携带原始读数的写操作。每次尝试发送前，[cove](https://code.hybscloud.com/cove) 都会检查客户端是否仍有权接收这条回复。

要直接控制单次文件或套接字操作，可以使用 [`Backend`](#选择-io-接口)。

[TCP 回显服务](#tcp-回显服务) · [UDP 数据包](#tcp-消息和-udp-数据包) · [读取文件](#读取文件) · [按任务查找示例](examples/README.md)

## 安装

示例需要 Go 1.27 或更高版本，以及启用了 `io_uring` 的 Linux 6.18 或更高版本。请参阅[平台支持](#平台支持)，确认处理器架构和可锁定内存上限。

如果已有 Go 模块，可以直接运行 `go get code.hybscloud.com/urex`。要从头跟着示例操作，请在同一台机器上打开两个终端，第一个运行服务器，第二个运行客户端。先在服务器终端创建一个 Go 模块。

```sh
mkdir echo
cd echo
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## TCP 回显服务

回显服务器会原样发回你输入的内容。在 `echo` 目录下，把[完整示例](examples/echo/README.md#run-the-server)保存为 `main.go`。请复制整个文件，包括导入部分。下面这两个函数展示了服务器的工作原理。

```go
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := serve(ctx); err != nil && err != context.Canceled {
		log.Fatal(err)
	}
}

func serve(ctx context.Context) error {
	echo := urex.NewEchoHandler(nil)
	return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
}
```

`main` 把上下文传给 `serve`，这样按 Ctrl+C 就能停止服务器。`NewEchoHandler(nil)` 让 `ListenAndServe` 在创建运行时后自动将处理器绑定到它。

**服务器终端** — 在 `echo` 目录中运行程序。服务器在本机（`127.0.0.1`）的 `9000` 端口等待连接，此时终端没有输出。

```sh
go run .
```

**客户端终端** — 用 OpenBSD netcat（`nc`）作为 TCP 客户端。它会把你输入的内容发送给服务器，并显示服务器的回复。

```sh
nc 127.0.0.1 9000
```

输入 `hello` 并按回车。通常会看到两行 `hello`，第一行是你输入的内容，第二行是服务器的回复。

保持这条连接，在第三个终端运行同一条 `nc` 命令，输入 `world` 并按回车。只有新客户端会收到 `world`。在服务器终端按 Ctrl+C，服务器停止，两条连接也会关闭。如果某个客户端终端里的 `nc` 仍在等待输入，也在那个终端按 Ctrl+C。

### 服务器如何处理一条连接

1. 客户端连接时，运行时接受连接，调用 `HandleAccept`，并传入标识这条连接的 `Conn`。
2. 数据到达时，`HandleData` 收到同一个 `Conn` 和一个字节切片。回显处理器将两者传给 `Runtime.Send`，随即返回，事件循环就能继续服务其他客户端。
3. 本地写入完成后，运行时调用 `HandleWritten`，将连接标识和写入的字节数传给处理器。客户端可以继续在这条连接上发送数据。

事件循环一次执行一个回调。每次回调都应尽快返回，让其他客户端的请求也能得到处理。[处理器事件](handler.go)

## 从字节流到消息

假设你想统计客户端发送的行数。直接统计 `HandleData` 的调用次数，得到的是 TCP 读取次数。第一次可能只读到 `"he"`，第二次才读到 `"llo\n"`。两次合起来才是一行。这里的 `\n` 表示按回车时发送的换行符。

可以在套接字和处理器之间加一个按行解码的中间件。在 `main.go` 中导入 `"fmt"`，保留 `main` 和 `serve` 的函数签名，只用下面的代码替换 `serve` 的函数体。

```go
echo := urex.NewEchoHandler(nil)
var lines int
mux := new(urex.ServeMux)
mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
mux.Handle(echo)
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(mux, splitLines)

err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
fmt.Printf("lines=%d\n", lines)
return err
```

`splitLines` 会收集字节，直到 `LineBoundary` 找到换行符。`urex.Apply` 让这一步先于 `ServeMux` 执行。它会按注册顺序调用处理器。每收到完整的一行，计数器先加一，回显处理器再把这一行连同换行符发回去。

发送 `hello`、一个空行和 `bye` 时，TCP 可能分成下面三次交付数据。第二次读取补齐了 `hello`，又读到一个空行，最后剩下的 `"by"` 要等下次读取才能凑成一行。

| 本次读到的字节 | 交给处理器的行 | 累计行数 |
|---|---|---|
| `"he"` | 尚无完整行 | 0 |
| `"llo\n\nby"` | `"hello\n"` 和 `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

再次运行 `go run .`，用 `nc 127.0.0.1 9000` 重新连接。输入 `hello` 后按回车，再按一次回车发送空行，最后输入 `bye` 并按回车。收到三次回显后，在服务器终端按 Ctrl+C，就能看到 `lines=3`。如果客户端还在等待输入，也在客户端终端按 Ctrl+C。[计数服务器](docs/middleware/README.md#count-and-echo-lines) · [消息格式](docs/middleware/README.md#matching-the-wire-format)

## 从回调到协议

现在把每行当作一个请求。服务器把 `hello` 转成 `HELLO`，发回结果，然后等待下一行。这一系列操作就是*协议*。继续使用同一个按行解码的中间件，只改变每行的处理方式。

如果上一步为计数器导入了 `"fmt"`，请从 `main.go` 中移除它。导入 `"bytes"` 和 [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont)，再次替换 `serve` 的函数体。

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

用 `go run .` 重启服务器，再用 `nc 127.0.0.1 9000` 重新连接。依次输入 `hello` 和 `bye`，每输入一行就按回车。保持连接，等待收到 `HELLO` 和 `BYE`。这里的 `bye` 只是普通请求。试完后在服务器终端按 Ctrl+C。如果客户端还在等待输入，也在客户端终端按 Ctrl+C。

`EffRequestReplyProtocol` 每次接收一行，用 `bytes.ToUpper` 转成大写，发送结果，然后等待下一行。传入自己编写的 `func([]byte) []byte` 函数就能改变服务的处理逻辑。[请求与回复示例](examples/request-reply/README.md)

`NewEffHandler` 为每条连接调用一次传入的函数。`conn` 标识客户端，函数返回的 [`kont.Eff`](https://code.hybscloud.com/kont) 描述接下来要做的事。一条连接等待 I/O 时，事件循环可以服务其他连接。

一次读取可能同时得到两行数据 `"hello\nbye\n"`。如果第二行到达时本地还没写完 `"HELLO\n"`，`EffHandler` 就会把第二行复制到队列中。`HandleWritten` 恢复协议执行后，下一次接收就能直接取到这一行。[输入排队示例](effhandler_internal_test.go)

### 不用套接字也能试运行协议

测试时，你可以扮演运行时的角色。先把 `"hello\n"` 交给协议，查看它准备发送的回复，再告诉它六个字节都已写完。最后一个字节是换行符。这里用 `1` 作为连接标识。

[`kont.Reify`](https://code.hybscloud.com/kont) 把协议变成可以逐步执行的表达式。[`kont.StepExpr`](https://code.hybscloud.com/kont) 执行到第一次接收时暂停。返回的 `recv` 是一个*挂起对象*，保存正在等待的操作和得到结果后要执行的代码。

在 `main.go` 所在的目录下新建 `protocol_test.go`，声明 `package main`，导入 `"bytes"`、`"fmt"`、[`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) 和 `"code.hybscloud.com/urex"`。把下面的代码放在 `func Example()` 中。

```go
protocol := urex.EffRequestReplyProtocol(1, bytes.ToUpper)
_, recv := kont.StepExpr(kont.Reify(protocol))

_, send := recv.Resume([]byte("hello\n"))
reply := send.Op().(urex.SendDataOp).Data
fmt.Printf("%q\n", reply)

_, next := send.Resume(len(reply))
fmt.Printf("%T\n", next.Op())
next.Discard()
// Output:
// "HELLO\n"
// urex.RecvDataOp
```

在 `echo` 目录运行 `go test -run '^Example$' .`。Go 会将打印的两行内容与 `// Output:` 注释逐行对照，测试通过时显示 `ok`。

第一次调用 `Resume` 时传入客户端发送的字节。通过 `send.Op()` 可以查看准备写出的数据。第二次调用 `Resume` 时传入已写入的字节数。程序最后打印下一个操作的类型，确认服务器已准备好再次接收数据。

| 调用 | 协议的下一步 | 预期输出 |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | 准备大写回复。 | `"HELLO\n"` |
| `send.Resume(len(reply))` | 等待下一行。 | `urex.RecvDataOp` |

每个挂起对象只能恢复一次。在这个例子中，每次调用 `Resume` 都会返回一个新的挂起对象。测试到第一次回复就结束，所以用 `next.Discard()` 丢弃尚未执行的下一次接收。[协议测试](protocol_test.go)

### 每条连接只收发一次

如果只需回复一次就关闭连接，可以在协议中指定写完后的操作。这个版本会回显第一次读到的字节，它们可能只是一行的一部分。

在 `main.go` 中保留 [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont)，移除上一个示例为大写转换导入的 `"bytes"`。用以下代码替换 `serve` 的函数体。

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` 将收到的字节传给函数。`SendThen` 等本地写入完成后再执行 `PerformClose`。

用 `go run .` 重启服务器。在客户端终端用 OpenBSD netcat 发送一个字节。

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` 只发送一个字节 `x`，不带换行符。服务器回显这个字节后关闭连接。回复结束时，`wc -c` 显示收到的字节数 `1`。再运行一次这条命令，就能看到服务器仍在接受新连接。[回显一段数据后关闭连接](examples/effect-protocol/README.md)

也可以用同样的方式描述通信双方的行为。[客户端与服务器](examples/client-dual/README.md) · [本地会话](examples/session-workflow/README.md)

<a name="design-principles"></a>

## 选择 I/O 接口

前面的示例都由 `ListenAndServe` 驱动事件循环。`urex` 在底层采用 [Proactor 模式](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)。程序先提交操作，稍后再处理结果。这个结果称为*完成事件*。可以根据应用接收结果的方式选择接口。

| 接口 | 应用中的用法 |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | 在回调中处理连接、数据包和定时器事件。运行时负责管理它接受的套接字。 |
| [`Backend`](agents/surfaces/backend.md) | 逐个提交文件读取等操作，按令牌将完成事件与请求配对。 |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | I/O 完成后，由 [`takt.Loop`](https://code.hybscloud.com/takt) 恢复挂起的计算。[运行示例](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | 订阅一次即可连续接收多个事件，例如同一监听套接字上陆续到来的连接。 |

### 自行驱动事件循环

用 `NewRuntime` 创建运行时，调用 `Listen` 添加监听地址，再调用 `Run` 驱动循环。编写 TCP 客户端时，用 `Connect` 发起连接，等到 `HandleConnect` 回调时发送第一条请求。使用默认的 TCP 处理器接口时，还可以用 `RegisterTimer` 定期触发 `HandleTicked`，例如汇报请求数。

如果应用已有事件循环，先调用一次 `Start`，然后在每轮循环中调用 `Poll`。空闲时，`Poll` 返回 [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox)，这时可以先处理其他工作或稍等片刻再轮询。结束时在同一个 goroutine 上调用 `Shutdown`。[手动轮询](examples/discard/README.md) · [连接策略](docs/policy.md)

### TCP 消息和 UDP 数据包

通过 TCP 发送二进制消息时，`Framed` 按照 `framer.BinaryStream` 格式在每段载荷前写入长度，接收端据此划分消息。如果协议自带编码格式，可以用 `ByteStream` 直接处理字节。两种方式都允许服务器在客户端结束写入后继续回复。[分帧通信](examples/native-framed/README.md) · [字节流](docs/transports.md#raw-streams)

传感器可以通过 UDP 在每个数据包中发送一个读数。每个数据报都有明确的边界和发送方地址。`DatagramOptions.OnPacket` 回调接收一个 `PacketView`。如果把这个参数命名为 `view`，就可以用 `view.Bytes()` 读取载荷，用 `view.Info().Peer` 确认发送方。要在回调结束后继续使用数据包，请在回调中调用 `Retain`，用完后调用 `Return` 归还。

用 `NewDatagrams` 创建数据报处理器，在创建运行时之前先添加它的 `Middleware()`，再将已绑定地址的 UDP 套接字传给 `BindFD`。调用成功后，运行时接管套接字。[配置 UDP](docs/transports.md#addressed-datagrams) · [收发数据包](examples/README.md#observe-packet-boundaries)

### 读取文件

假设程序在顺序扫描文件，偶尔需要提前查看后面的内容。用 `Backend` 从指定偏移量读取数据，可以保留顺序扫描时的文件位置。

从内容为 `abcdefghijklmnop` 的文件开头读起，使用四字节缓冲区，每次只提交一个 `ReadOp`。`Offset` 为 `-1` 时，从当前位置读取并推进文件位置。指定非负偏移量时，从文件开头按字节计数，首字节的位置是零。第三次读取跳到偏移量 `12` 处的 `m`。下一次顺序读取仍从 `i` 开始。

| `Offset` | 读到的字节 | 下次顺序读取的位置 |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

保存 `Backend.Submit` 成功时返回的令牌。调用 `Backend.Poll(completions)` 时传入非空切片。空闲时轮询会返回 `(0, nil)`。返回 `(n, nil)` 时，在 `completions[:n]` 中查找 `Completion.Token` 与令牌匹配的记录。

读取完成前，保持文件打开，不要访问缓冲区。先检查完成记录的 `Err`，读取成功后再从 `Value.Res` 获取实际读取的字节数。[文件操作示例](operation_test.go) · [资源生命周期](agents/INDEX.md)

## 输入结束后发送回复

按行处理的服务器用换行符判断每个请求的结束位置。[带权限检查的 TCP 服务器](examples/guarded-runtime/README.md#follow-one-reply)则要求输入恰好两个字节，随后是输入结束信号（EOF）。客户端发送两个字节 `07 35`（以十六进制表示），只关闭连接的写方向，继续读取回复。`ByteStream` 分别报告数据和 EOF，服务器确认长度后，将第二个字节按位取反，回复 `07 ca`。

现在用这两个字节标识一个传感器。对于键 `07 35`，希望服务器返回读数 42。还需要区分读数为零和传感器不存在这两种情况，所以回复中用一个字节表示状态，另一个字节表示读数。

### 运行查询服务

1. 在 `echo` 目录下创建 `lookup` 文件夹。把带权限检查的服务器的 [`main.go`](examples/guarded-runtime/main.go) 和 [`reply.go`](examples/guarded-runtime/reply.go) 复制进去。保留回显服务器原来的 `main.go`。
2. 打开 `lookup/reply.go`，找到 `prepareReply`。把从 `worker :=` 开始、到匿名函数结尾的 `})` 为止的整条赋值语句替换为一行 [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess)。
3. 在 `lookup/reply.go` 末尾、已有函数之外添加以下代码。表里存放了两个读数。`ok` 为真时，回复的第一个字节为零，第二个字节是读数。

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

按 Ctrl+C 停止之前的服务器。在服务器终端的 `echo` 目录下启动查询服务。

```sh
go run ./lookup -listen 127.0.0.1:9000
```

在客户端终端运行下面的命令。`printf` 读取八进制转义序列 `\007` 和 `\065`，发出两个字节，写成十六进制就是 `07 35`。OpenBSD netcat 的 `-N` 选项会关闭客户端的写方向，让服务器知道查询键已发送完毕。`od` 以十六进制显示回复。[OpenBSD netcat 手册](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

你会看到 `00 2a`。第一个字节 `00` 表示键存在。第二个字节 `2a` 是 42 的十六进制表示。

服务器每次只处理一次查询，随后退出。尝试下表中的每种情况时，都要重新启动服务器，只改客户端命令中的第二个八进制转义序列（`\065`）。每次查询都会建立一条新连接。

| 第二个转义序列 | 查询键 | 回复 | 含义 |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | 读数为 42（十六进制 `2a`）。 |
| `\066` | `07 36` | `00 00` | 读数为零。 |
| `\067` | `07 37` | `01 00` | 查询键不存在。 |

### 从查询读数到发回客户端

查询服务的代码已经写好了。下面三个片段取自刚才的程序，带你从第一个字节开始，跟踪 `07 35` 如何得到回复 `00 2a`。

#### 识别完整的查询键

第一次读取可能只收到一个字节。即使收齐了两个字节，服务器仍需确认是否还有第三个。`OnData` 报告收到的字节，`OnEnd` 报告输入结束。[`reply.go`](examples/guarded-runtime/reply.go) 中的 [`tempo.Both`](https://code.hybscloud.com/tempo) 将每个事件传给两个观察器。一个记住查询键，另一个记录客户端是否已结束写入。下面模拟分两次收到请求的过程。

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

每次调用 `Step` 都会返回下一个状态。`h.Observe()` 同时给出两项观察结果。在下一个示例中，`input.Left` 保存查询键及其长度，`input.Right` 表示输入是否已经结束。

| 事件 | 已收到的查询键字节 | 输入已结束 | 下一步 |
|---|---|---|---|
| 第一次读取 | `07` | 否 | 等待第二个字节。 |
| 第二次读取 | `07 35` | 否 | 等待 EOF 以确认长度。 |
| 输入结束（EOF） | `07 35` | 是 | 查询读数。 |

一次读到 `07 35` 和分两次读到这两个字节，得到的观察结果相同。服务器只需保留查询键、长度和 EOF 标记。每次 `OnData` 返回时，运行时就可以回收这次交付的输入块。

#### 只准备一次回复

在 `wireReply.prepareReply` 中，`front` 和 `worker` 是同一个 Go 程序的两个部分，通过 [sess](https://code.hybscloud.com/sess) 在本地交换值。`front` 发出查询键并等待回复。`worker` 收到键后调用 `lookup`，再把结果发回去。

```go
input := h.Observe()
if !input.Right || input.Left.length != 2 {
	return nil
}
front := sess.ExprSendThen(input.Left.bytes, sess.ExprRecvBind(sess.ExprCloseDone[[2]byte]))
worker := sess.ExprRecvBind(lookup)
r.body, _ = sess.RunExpr(front, worker)
_, pending := takt.Step(kont.ExprPerform(r))
return pending
```

[`sess.RunExpr`](https://code.hybscloud.com/sess) 执行这次交换，并把 `00 2a` 存入 `r.body`。此时客户端仍在等待。[`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) 描述往套接字写入的操作，[`takt.Step`](https://code.hybscloud.com/takt) 在写入之前暂停。服务器把这一步保存在 `pending` 中。

在转大写的示例中，你传入字节数来恢复发送操作。这里的写操作挂起后，得到的对象类型是 [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont)。运行时接受回复后，写入方用回执恢复执行。

#### 每次尝试发送前检查权限

读数已经确定，客户端的权限却可能改变。[事件循环](examples/guarded-runtime/main.go)每次调用 `replyWriter.offer` 时，`policy.Local` 都会读取当前权限。如果客户端仍有权限，[`cove.CheckSuspensionExpr`](https://code.hybscloud.com/cove) 将权限与待执行的写入配对，得到 `view`。写入方在同一个 goroutine 上立即将 `view` 传给 [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt)。

```go
grant, live := policy.Local(w.endpoint)
if !live {
	return nil, pending, urex.ErrClosed
}
view, allowed := cove.CheckSuspensionExpr(*grant, pending, cove.ExprAtom(func(g bool) bool { return g }))
if !allowed {
	return nil, pending, nil
}
receipt, next, err := takt.AdvanceSuspension(w, view)
return receipt, next.Suspension, err
```

写入方调用 `ByteStream.Borrow` 借用缓冲区，复制回复，用 `Commit` 封存数据，再把记录交给 `TrySend`。记录一经接受，[takt](https://code.hybscloud.com/takt) 就用回执恢复执行。服务器在轮询时调用 `receipt.Observe()`，查看写入结果和字节数。

如果唯一的输出缓冲区正忙，`Borrow` 会返回 [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox)。服务器保留 `pending`，下次尝试时重新检查权限。检查通过后，就能为同一个写操作取得新的 `view`，无需再次查询读数。

假设读数在等待期间从 42 升到了 43。如果仍有发送权限，客户端收到的就是 `00 2a`，即最初查到的 42。如果权限在重试前已被撤销，服务器会丢弃待执行的写操作，客户端只会读到 EOF。 [权限变更与重试](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### 对同一个写操作检查两次权限

无需启动服务器就能测试允许和拒绝两种结果。在 `reply.go` 旁边创建 `lookup/lookup_test.go`。声明 `package main`，导入 `"fmt"`、[`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) 和 [`"code.hybscloud.com/cove"`](https://code.hybscloud.com/cove)。把下面的代码放在 `func Example()` 中。

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07, 0x35})
h = h.Step(inputEvent{end: true})

var r wireReply
pending := r.prepareReply(h)
defer pending.Discard()

allow := cove.ExprAtom(func(grant bool) bool { return grant })
for _, grant := range []bool{true, false} {
	_, ok := cove.CheckSuspensionExpr(grant, pending, allow)
	fmt.Printf("% x %t\n", r.body, ok)
}
// Output:
// 00 2a true
// 00 2a false
```

在 `echo` 目录中运行 `go test -run '^Example$' ./lookup`。第一次检查允许写入，第二次拒绝写入。两次看到的回复都是 `00 2a`。权限检查后写入仍处于挂起状态，因此示例可以检查两次，最后丢弃一次。在服务器中，`TrySend` 成功后，记录就交给了运行时。之后再撤销权限也无法收回这次写入。

## 为玩家分配房间

[房间服务](examples/match/README.md)展示了如何用这些接口构建应用。玩家请求在指定房间池中分配一个席位。[`dispatch`](dispatch/example_test.go) 将请求代码或路径映射到操作，[`lobby`](lobby) 选择房间并记录分配结果。

用 [`lobby.NewWithPolicy`](lobby/example_test.go) 指定房间分配策略。例如，可以优先选择人数最少的开放房间。

即使所有玩家都停在原地，加入房间也会改变彼此的可见性。[`interest`](interest/examples/scene/README.md) 为每位玩家计算各自的视图。[跟踪两个 TCP 事件循环中的请求](examples/lobbytcp/README.md) · [比较玩家视图](examples/testdata/roomview/README.md)

### 按入座人数决定是否需要邀请

假设第一位玩家可以直接入座。只要大厅里还有玩家在座，新玩家就需要邀请才能加入。在 [`ExampleRequireEffects`](lobby/example_test.go) 中，只有玩家 9 收到了邀请。

| 玩家 | 请求前已入座人数 | 邀请检查 | 示例输出 |
|---|---|---|---|
| 7 | 0 | 无需检查 | `7 true` |
| 8 | 1 | 没有邀请 | `8 false` |
| 9 | 1 | 已获邀请 | `9 true` |

玩家 8 没有入座，所以玩家 9 申请加入时，已入座的人数仍然是 1。

`lobby.History` 用 [tempo](https://code.hybscloud.com/tempo) 在每次成员变更生效时更新人数。[kont](https://code.hybscloud.com/kont) 表达式读取这个人数，只有人数大于零时才询问玩家是否有邀请。处理函数收到的 [`cove.View`](https://code.hybscloud.com/cove) 将查询与当前候选信息放在一起，函数可以从中读取玩家 ID 来判断是否有邀请。

### 回复丢失后重试

假设第 1 号请求使用代码 `0x2101`，服务器返回 `PoolFull`。回复在途中丢失，随后有了空位。客户端可以改用等价的路径 `/match/fill` 重试第 1 号请求。如果玩家仍有权限，同一会话会收到原来的 `PoolFull` 决定。序号为 2 的新请求则可以获得这个席位。[请求标识](examples/match/README.md#retry-under-another-name)

## 缓冲区与重试

传给 `HandleData` 的输入切片只在本次回调期间有效。发送非空 TCP 数据时，`Runtime.Send` 会复制它接受的字节，调用返回后就可以复用自己的发送缓冲区。

通过 `HandleWritten` 可以统计本地写入的字节数。如果应用需要知道对端何时处理完消息，可以让对端在处理完成后发回确认。

[iox](https://code.hybscloud.com/iox) 的 `ErrWouldBlock` 表示操作需要等待。该由谁重试，取决于这次调用是否已经接受了数据。

| 调用 | 返回值 | 下一步 |
|---|---|---|
| `Runtime.Send` | `nil` | 运行时已将写操作排队或提交给内核。通过 `HandleWritten` 得知写入何时完成。 |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | 运行时已经接收了数据。只要连接仍然打开，`Poll` 就会重试提交。再次发送可能导致重复写入。 |
| `Runtime.Send` | `ErrSendQueueFull` | 运行时在复制前就拒绝了这次发送。数据量不超过 `MaxPendingSendBytes` 时，可在该连接的 `HandleWritten` 回调后重试并检查结果。超过上限时应分段发送。 |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | 尚未取得可写缓冲区。保留数据，等有可用容量时再借用。 |

内置回显处理器将 `ErrSendQueueFull` 报告给 `HandleError`，并丢弃这段数据。要在自己的处理器中重试，请在 `HandleData` 返回前复制数据，并限制保留的数据量。

使用 `ByteStream` 或 `Framed` 时，先调用 `Borrow` 取得可写缓冲区，再用 `Commit` 将写入的数据封存为 `Record`。如果 `TrySend` 失败，记录仍归调用方所有。可以在条件允许时重试，或调用 `Record.Return` 归还记录。

`TrySend` 成功后，运行时接管记录并返回 `Receipt`。轮询时调用 `Observe` 查看进度。等 `Done` 和 `Released` 都为真后，检查最终结果 `Err` 和已写入的载荷字节数 `Written`。即使写入失败，也要调用 `Receipt.Return` 归还回执。[发送回执](docs/native.md#output) · [重试写入](agents/skills/retry-a-write.md)

## 平台支持

支持的架构包括 amd64、arm64、riscv64 和 loong64。默认的 arm64 构建要求 FEAT_LSE2。生产构建和基准测试使用支持 `atomix` 内建函数的 Go 编译器，以便内联原子操作。[编译器发行版](https://github.com/hayabusa-cloud/go/releases)

每个环默认注册 64 MiB 的缓冲区。设置可锁定内存上限（`RLIMIT_MEMLOCK`）时，请将同一账户下所有活跃环的缓冲区和内核队列占用的内存都计算在内。[内存配置示例与基准测试](docs/performance.md#locked-memory)

本项目的设计受到 [sox](https://code.hybscloud.com/sox) 的启发。

## 许可证

[MIT 许可证](LICENSE)。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
