# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

在 Linux 上用 Go 构建异步网络服务，执行异步文件 I/O。

[English](README.md) | **简体中文** | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

## 概述

`urex` 是面向 Go 的 I/O 运行时，通过 Linux 的 `io_uring` 接口为 TCP、UDP 和文件提供异步 I/O。

使用 `Runtime` 时，一个 goroutine 就能服务多条连接。事件循环向内核提交 I/O 操作，并在操作完成时调用相应的处理函数。

使用默认的 TCP 接口时，你可以直接处理各个事件，也可以按一条连接上的读写顺序来描述协议。数据到达或写入完成时，[`EffHandler`](#从回调到协议) 会让协议从暂停处继续执行。等待期间，事件循环可以服务其他连接。你也可以自行提供读写结果，[无需套接字就能测试同一套协议](#不用套接字也能试运行协议)。

如果需要直接管理 TCP 发送缓冲区，可以选择 `ByteStream` 或 `Framed`。`TrySend` 一旦接受一条记录，运行时就会接管这条记录并返回[回执](#缓冲区与重试)。回执分别报告本地写入结果和缓冲区的释放情况。关闭服务时，即使写入已确定失败，内核也可能仍在使用缓冲区。

如果要直接管理套接字或文件 I/O，[`Backend`](#选择-io-接口) 会为每个已接受的请求返回一个令牌，用于将请求和结果配对。

[TCP 回显服务](#tcp-回显服务) · [读数查询服务](#运行查询服务) · [UDP 数据包](#tcp-消息和-udp-数据包) · [读取文件](#读取文件) · [按任务查找示例](examples/README.md)

## 安装

示例需要 Go 1.27 或更高版本，以及启用了 `io_uring` 的 Linux 6.18 或更高版本。请参阅[平台支持](#平台支持)，确认处理器架构和可锁定内存上限。

在同一台机器上打开两个终端。在服务器终端中创建 `echo` 模块。

```sh
mkdir echo
cd echo
export GOWORK=off
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## TCP 回显服务

在 `echo` 目录中，将[完整示例](examples/echo/README.md#run-the-server)保存为 `main.go`。以下片段展示回显服务器如何启动和停止。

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

`main` 把上下文传给 `serve`，这样按 Ctrl+C 就能停止服务器。在 `serve` 中，`NewEchoHandler(nil)` 创建回显处理器，`ListenAndServe` 运行事件循环。

在**服务器终端**的 `echo` 目录下运行程序。服务器会监听本机 `127.0.0.1` 的 `9000` 端口，等待连接时不会输出任何内容。

```sh
go run .
```

在**客户端终端**用 OpenBSD netcat（`nc`）连接服务器。

```sh
nc 127.0.0.1 9000
```

输入 `hello` 并按回车。大多数终端会显示两行 `hello`，第一行是你的输入，第二行是服务器的回显。

保持第一个客户端的连接。在第三个终端运行同一条 `nc` 命令，输入 `world` 并按回车。只有第二个客户端会收到 `world`。在服务器终端按 Ctrl+C 关闭两条连接。如果客户端还在等待输入，也在相应终端按 Ctrl+C。

### 服务器如何处理一条连接

1. 客户端连接时，运行时接受连接，调用 `HandleAccept`，并传入标识这条连接的 `Conn`。
2. 数据到达时，`HandleData` 收到同一个 `Conn` 和一个仅在回调期间有效的字节切片。回显处理器请求运行时把这段数据的副本通过原连接发回客户端。
3. 本地写入完成后，运行时调用 `HandleWritten`，将连接标识和写入的字节数传给处理器。客户端可以继续在这条连接上发送数据。

两个客户端共用事件循环所在的 goroutine。每次[回调](handler.go)都应尽快返回，避免阻塞其他客户端的处理。

## 从字节流到消息

一行数据可能分多次到达。`HandleData` 可能先收到 `"he"`，再收到 `"llo\n"`。统计行数时，以按回车发送的换行符（`\n`）为界。

加入*中间件*，先把字节拼成完整的行，再交给处理器。在 `main.go` 中导入 `"fmt"`。保留 `main`，只替换 `serve` 的函数体。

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

`urex.Apply` 将 `splitLines` 放在 `ServeMux` 之前。每当 `LineBoundary` 找到一个换行符，`ServeMux` 就按注册顺序把整行交给各个处理器。计数器先累加行数，回显处理器再把这一行连同换行符一起发回去。

第二次读取补齐了 `hello`，还读到了一个空行。解码器保留 `"by"`，等下次读取时拼成 `bye`。

| 本次读到的字节 | 交给处理器的行 | 累计行数 |
|---|---|---|
| `"he"` | 尚无完整行 | 0 |
| `"llo\n\nby"` | `"hello\n"` 和 `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

用 `go run .` 重启服务器，用 `nc 127.0.0.1 9000` 重新连接。依次发送 `hello`、一个空行和 `bye`。收到三次回显后，在服务器终端按 Ctrl+C 查看 `lines=3`。[计数服务器](docs/middleware/README.md#count-and-echo-lines) · [消息格式](docs/middleware/README.md#matching-the-wire-format)

## 从回调到协议

现在处理器每次都能收到完整的一行，可以把每一行当作一个请求。下面的*协议*把 `hello` 转成 `HELLO`，发出回复，等本地写入完成后再处理下一行。

如果上一步为计数器导入了 `"fmt"`，请从 `main.go` 中移除它。导入 `"bytes"` 和 [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont)，再次替换 `serve` 的函数体。

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

用 `go run .` 重启服务器，用 `nc 127.0.0.1 9000` 重新连接。分两行发送 `hello` 和 `bye`。服务器依次回复 `HELLO` 和 `BYE`，并保持连接。按 Ctrl+C 停止服务器。

每接受一条连接，传给 `NewEffHandler` 的函数都会执行一次。它返回的 [`kont.Eff`](https://code.hybscloud.com/kont) 描述了连接 `conn` 使用的协议。

`EffRequestReplyProtocol` 对每一行调用一次 `bytes.ToUpper`。要自定义回复，传入自己的 `func([]byte) []byte` 函数即可。返回非空回复会继续处理请求，返回 `nil` 则会关闭连接。[请求与回复示例](examples/request-reply/README.md)

一次读取就可能收到两行 `"hello\nbye\n"`。协议等待 `"HELLO\n"` 在本地写完时，`EffHandler` 会复制第二行并将副本放入队列。`HandleWritten` 恢复协议后，下一次接收就能立即取出该副本。[输入排队示例](effhandler_internal_test.go)

### 不用套接字也能试运行协议

将 `"hello\n"` 作为连接 `1` 的读取结果传给协议，查看它准备发送的回复，再报告包括换行符在内的六个字节都已写入。

[`kont.Reify`](https://code.hybscloud.com/kont) 把协议转换为可以逐步执行的表达式。[`kont.StepExpr`](https://code.hybscloud.com/kont) 将表达式执行到第一次接收操作，返回一个*挂起对象* `recv`。它保存着待执行的操作，以及收到结果后要继续执行的代码。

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

每次调用 `Resume` 都会提供一个结果，让协议推进到下一个操作。先用 `send.Op()` 查看准备写入的内容，再检查写入完成后的操作类型。

| 调用 | 协议的下一步 | 预期输出 |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | 准备大写回复。 | `"HELLO\n"` |
| `send.Resume(len(reply))` | 等待下一行。 | `urex.RecvDataOp` |

每个挂起对象只能恢复一次。在这个测试中，每次调用 `Resume` 都会返回一个新的挂起对象。测试到第一次回复就结束了，因此用 `next.Discard()` 丢弃尚未执行的下一次接收。[协议测试](protocol_test.go)

### 每条连接只收发一次

这个协议回显第一次读到的数据，写完后就关闭连接。由于没有按行解码，读到的可能只是半行。

在 `main.go` 中保留 [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont)，移除上一个示例为大写转换导入的 `"bytes"`。用以下代码替换 `serve` 的函数体。

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` 把读到的第一段字节传给函数。`SendThen` 等本地写入完成后才执行 `PerformClose`。

用 `go run .` 重启服务器。在客户端终端用 OpenBSD netcat 发送一个字节。

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` 发送 `x`，不带换行符。服务器回显这个字节后关闭连接，因此 `wc -c` 输出 `1`。再次运行命令即可建立新连接。[回显一段数据后关闭连接](examples/effect-protocol/README.md)

要了解如何描述通信双方的行为，参见[客户端与服务器](examples/client-dual/README.md)和[本地会话](examples/session-workflow/README.md)。

## 输入结束后发送回复

[带权限检查的 TCP 服务器](examples/guarded-runtime/README.md#follow-one-reply)要求输入恰好为两个字节，随后是输入结束信号（EOF）。客户端发送十六进制字节 `07 35`，只关闭写方向，继续读取回复。

`ByteStream` 分别报告数据和 EOF。收到 EOF 并确认长度后，服务器将第二个字节按位取反，回复 `07 ca`。

现在用这两个字节作为传感器的查询键。键 `07 35` 对应的读数是 42。服务器在读数前加一个状态字节，让客户端能区分读数为零和查无此键这两种情况。

### 运行查询服务

1. 在 `echo` 下创建 `lookup` 目录，将带权限检查的服务器的 [`main.go`](examples/guarded-runtime/main.go) 和 [`reply.go`](examples/guarded-runtime/reply.go) 复制进去。
2. 打开 `lookup/reply.go`，找到 `prepareReply`。把从 `worker :=` 开始、到匿名函数结尾的 `})` 为止的整条赋值语句替换为一行 [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess)。
3. 将以下代码追加到 `lookup/reply.go` 末尾。`ok` 为真时，回复的首字节为零，后面是读数。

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

按 Ctrl+C 停止之前的服务器。在服务器终端的 `echo` 目录下启动查询服务，并在启动后一分钟内发送查询请求。

```sh
go run ./lookup -listen 127.0.0.1:9000
```

在客户端终端用 `printf` 发送查询键。八进制转义序列 `\007` 和 `\065` 对应的两个字节用十六进制表示就是 `07 35`。OpenBSD netcat 的 `-N` 选项让它在输入结束时关闭写方向，`od` 则以十六进制显示回复。[OpenBSD netcat 手册](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

回复 `00 2a` 中，`00` 表示键存在，`2a` 是读数 42 的十六进制表示。

服务器在一次查询后退出。要试另一个键，请重启服务器并修改客户端命令中的第二个八进制转义序列（`\065`）。

| 第二个转义序列 | 查询键 | 回复 | 含义 |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | 读数为 42（十六进制 `2a`）。 |
| `\066` | `07 36` | `00 00` | 读数为零。 |
| `\067` | `07 37` | `01 00` | 查询键不存在。 |

### 从查询读数到发回客户端

以下片段展示了从键 `07 35` 得到回复 `00 2a` 的过程，无需再修改代码。

#### 识别完整的查询键

`OnData` 可能分几次收到查询键。即使已经收到了两个字节，后面也可能还有第三个。直到 `OnEnd` 报告输入结束，服务器才能确认最终长度。

在 [`reply.go`](examples/guarded-runtime/reply.go) 中，[`tempo.Both`](https://code.hybscloud.com/tempo) 将每个事件传给两个观察器。一个记录查询键及其长度，另一个记录输入是否结束。下面模拟分两次读到这两个字节的过程。

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

`Step` 返回下一个状态。在 `h.Observe()` 的结果中，`input.Left` 保存查询键及其长度，`input.Right` 表示是否已收到 EOF。

| 事件 | 已收到的查询键字节 | 输入已结束 | 下一步 |
|---|---|---|---|
| 第一次读取 | `07` | 否 | 等待第二个字节。 |
| 第二次读取 | `07 35` | 否 | 等待 EOF 以确认长度。 |
| 输入结束（EOF） | `07 35` | 是 | 查询读数。 |

无论一次还是分两次读到 `07 35`，服务器最终都会到达同一状态。它只保留查询键、长度和 EOF 标记，所以每次 `OnData` 返回后，运行时就能释放这次收到的数据块。

#### 只准备一次回复

`wireReply.prepareReply` 用 [sess](https://code.hybscloud.com/sess) 连接两个本地角色。`front` 把键发给 `worker`，后者调用 `lookup` 并发回结果。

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

[`sess.RunExpr`](https://code.hybscloud.com/sess) 执行这次本地通信，把 `00 2a` 存入 `r.body`。接下来要把回复发给客户端。[`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) 描述套接字写操作，[`takt.Step`](https://code.hybscloud.com/takt) 让计算在写入前暂停。服务器将挂起对象保存在 `pending` 中。

在大写转换示例中，协议等本地写入完成后才用已写入的字节数恢复执行。这里的挂起对象类型是 [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont)。运行时一接受回复，协议就用回执恢复执行。之后通过回执跟踪写入进度。

#### 每次尝试发送前检查权限

回复内容已经确定，客户端的权限仍可能变化。[事件循环](examples/guarded-runtime/main.go)每次调用 `replyWriter.offer` 时，`policy.Local` 都会读取当前权限。[`step.Observe`](https://pkg.go.dev/code.hybscloud.com/cove/step#Observe) 将权限与待执行的写操作配对，生成新的 `view`。如果 `view.PendingIf` 确认客户端仍有权限，写入方就立即在同一个 goroutine 上把 `view` 传给 [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt)。

```go
grant, live := policy.Local(w.endpoint)
if !live {
	return nil, pending, urex.ErrClosed
}
view := step.Observe(*grant, pending)
if !view.PendingIf(func(g bool) bool { return g }) {
	return nil, pending, nil
}
receipt, next, err := takt.AdvanceSuspension(w, view)
return receipt, next.Suspension, err
```

写入方调用 `ByteStream.Borrow` 借用缓冲区，复制回复，用 `Commit` 封存数据，再把记录交给 `TrySend`。记录一经接受，[takt](https://code.hybscloud.com/takt) 就用回执恢复执行。服务器在轮询时调用 `receipt.Observe()`，查看写入结果和字节数。

在上面的示例中，服务器有权发送回复，唯一的输出缓冲区也处于空闲状态。[服务器测试](examples/guarded-runtime/reply_test.go)还覆盖了缓冲区被占用的情况。此时 `Borrow` 返回 [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox)，服务器保留 `pending`。重试时，服务器通过新的 `view` 再次检查权限，无需重复查询读数。

示例中的读数是固定的。如果换成实时传感器，读数可能在等待期间从 42 升到 43。重试成功后，服务器发送的仍是 `00 2a`，即最初的读数 42。如果重试前权限已被撤销，服务器就会丢弃待执行的写操作，客户端只会读到 EOF，收不到回复。[权限变更与重试](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### 对同一个写操作检查两次权限

无需启动服务器就能测试允许和拒绝两种结果。在 `reply.go` 旁边创建 `lookup/lookup_test.go`。声明 `package main`，导入 `"fmt"`、[`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) 和 [`"code.hybscloud.com/cove/step"`](https://pkg.go.dev/code.hybscloud.com/cove/step)。把下面的代码放在 `func Example()` 中。

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07, 0x35})
h = h.Step(inputEvent{end: true})

var r wireReply
pending := r.prepareReply(h)
defer pending.Discard()

allow := func(grant bool) bool { return grant }
for _, grant := range []bool{true, false} {
	ok := step.Observe(grant, pending).PendingIf(allow)
	fmt.Printf("% x %t\n", r.body, ok)
}
// Output:
// 00 2a true
// 00 2a false
```

在 `echo` 目录下运行 `go test -run '^Example$' ./lookup`。两次检查看到的都是 `00 2a`。第一次允许写入，第二次拒绝写入。检查权限后，写操作仍处于挂起状态，所以测试可以检查两次，最后只丢弃一次。

`TrySend` 一旦成功，此后即使权限发生变化，也无法撤回这次写入。即便超过了一分钟的时限，服务器也会继续轮询，直到可以归还回执。

## 缓冲区与重试

回显服务器的输入切片只在 `HandleData` 回调期间有效。`Runtime.Send` 会复制它接受的字节，因此调用返回后即可复用发送缓冲区。

`HandleWritten` 报告本地写入的字节数。如果需要知道对端何时处理完一条消息，可以让对端在处理完成后发回确认。

`Runtime.Send` 和 `ByteStream.Borrow` 都可能返回 [iox](https://code.hybscloud.com/iox) 的 `ErrWouldBlock`。该由谁重试，取决于运行时是否已接受这些字节。

| 调用 | 返回值 | 下一步 |
|---|---|---|
| `Runtime.Send` | `nil` | 运行时已将写操作排队或提交给内核。通过 `HandleWritten` 得知写入何时完成。 |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | 运行时已经接收了数据。只要连接仍然打开，`Poll` 就会重试提交。再次发送可能导致重复写入。 |
| `Runtime.Send` | `ErrSendQueueFull` | 运行时在复制前就拒绝了这次发送。如果数据量不超过 `MaxPendingSendBytes`，可以在该连接的 `HandleWritten` 回调后重试并检查结果。超过上限时，只有协议允许才能分段发送。 |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | 尚未取得可写缓冲区。保留数据，等有可用容量时再借用。 |

如果回显服务器的发送队列已满，内置处理器会在 `HandleData` 返回前调用 `HandleError`，传入 `ErrSendQueueFull`。示例中的 `HandleError` 是空方法，因此这段数据会被静默丢弃。要在自己的处理器中重试，请在返回前复制数据，并限制保留的数据量。

查询服务使用 `ByteStream`。无论选择 `ByteStream` 还是 `Framed`，调用 `Runtime.Send` 都会返回 `ErrFramedOnly`。发送记录时，先用 `Borrow` 借用可写缓冲区，填入数据，再用 `Commit` 将其封存为 `Record`。将记录传给 `TrySend`。如果调用失败，记录仍归你所有。可以在合适时机重试，或调用 `Record.Return` 释放记录。

`TrySend` 成功后，运行时接管记录并返回 `Receipt`。轮询时调用 `Observe` 查看进度。`Done` 为真时，`Err` 就已确定。已写入的载荷字节数 `Written` 仍可能增加，直到 `Released` 为真，表明运行时已不再使用缓冲区。等两个标记都为真后，检查结果并调用一次 `Receipt.Return` 释放记录槽位。即使写入失败，这一步也不能省略。[发送回执](docs/native.md#output) · [重试写入](agents/skills/retry-a-write.md)

## 为玩家分配房间

即使本地写入成功，客户端也可能没收到回复。在[房间服务](examples/match/README.md)中，[`dispatch`](dispatch/example_test.go) 将请求代码或路径映射到操作，[`lobby`](lobby) 尝试为玩家分配席位，并记录结果，包括被拒绝的情况。玩家在同一个仍有效的会话中重发上一次请求时，只要再次通过授权检查，服务器就会返回原来的结果。

用 [`lobby.NewWithPolicy`](lobby/example_test.go) 优先选择人数最少的开放房间，或指定其他分配策略。

即使所有玩家都停在原地，加入房间也会改变彼此的可见性。[`interest`](interest/examples/scene/README.md) 为每位玩家计算各自的视图。[跟踪两个 TCP 事件循环中的请求](examples/lobbytcp/README.md) · [比较玩家视图](examples/roomview/README.md)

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

假设玩家用序号 1 和代码 `0x2101` 申请席位。服务器返回 `PoolFull`，但回复丢失了，随后又有了空位。客户端在同一个仍然有效的会话中，改用等价路径 `/match/fill` 重试上一次请求。如果玩家仍有权限，服务器会返回原来的 `PoolFull` 结果。序号为 2 的新请求则有机会获得这个席位。[请求标识](examples/match/README.md#retry-under-another-name)

<a name="design-principles"></a>

## 选择 I/O 接口

回显服务器用 `ListenAndServe` 驱动 `Runtime` 的事件循环，查询服务则直接调用 `Poll`。两者都采用 [Proactor 模式](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)。程序先提交操作，稍后再处理结果，这个结果称为*完成事件*。

| 接口 | 应用中的用法 |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | 在回调中处理连接、数据包和定时器事件。运行时负责管理它接受的套接字。 |
| [`Backend`](agents/surfaces/backend.md) | 逐个提交文件读取等操作，按令牌将完成事件与请求配对。 |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | I/O 完成后，由 [`takt.Loop`](https://code.hybscloud.com/takt) 恢复挂起的计算。[运行示例](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | 订阅一次即可连续接收多个事件，例如同一监听套接字上陆续到来的连接。 |

### 自行驱动事件循环

要自行配置事件循环，先用 `NewRuntime` 创建运行时，用 `Listen` 添加监听器，再调用 `Run`。如果编写 TCP 客户端，可以用 `Connect` 发起连接，在 `HandleConnect` 中发送第一个请求。使用默认的 TCP 处理器接口时，还可以用 `RegisterTimer` 定期触发 `HandleTicked`，例如定期报告请求数。

如果应用已有事件循环，先调用一次 `Start`，然后在每轮循环中调用 `Poll`。空闲时，`Poll` 返回 [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox)，这时可以先处理其他工作或稍等片刻再轮询。结束时在同一个 goroutine 上调用 `Shutdown`。如果返回 `ErrDrainTimeout`，请稍后在该 goroutine 上重试 `Shutdown`。[手动轮询](examples/discard/README.md) · [连接策略](docs/policy.md)

### TCP 消息和 UDP 数据包

查询服务的协议自行定义消息格式，因此使用 `ByteStream`。如果消息以长度为前缀，可以用 `Framed`。它按 `framer.BinaryStream` 格式在载荷前写入长度，接收端据此划分消息。两种接口都允许服务器在客户端结束写入后继续回复。[分帧通信](examples/native-framed/README.md) · [字节流](docs/transports.md#raw-streams)

UDP 保留数据报的边界，因此传感器可以用一个数据报发送一个读数。`DatagramOptions.OnPacket` 收到的参数 `view` 是借用的 `PacketView`。将 `view.Bytes()` 当作完整读数解析之前，请先检查 `view.Info().Truncated`。`view.Info().Peer` 给出发送方地址。如果回调结束后还需要保留数据报，请在回调中调用 `Retain`，用完后调用 `Return` 归还借用的数据报。

用 `NewDatagrams` 创建数据报处理器，在创建运行时之前先添加它的 `Middleware()`，再将已绑定地址的 UDP 套接字的文件描述符传给 `BindFD`。调用成功后，运行时接管套接字。如果调用失败，描述符仍归调用方所有。[配置 UDP](docs/transports.md#addressed-datagrams) · [收发数据包](examples/README.md#observe-packet-boundaries)

### 读取文件

读取文件时，可以用 `Backend` 直接提交操作。假设你在顺序扫描文件，偶尔需要提前查看后面的内容。指定偏移量读取，就能保持当前的扫描位置不变。

从内容为 `abcdefghijklmnop` 的文件开头读起，使用四字节缓冲区，每次只提交一个 `ReadOp`。`Offset` 为 `-1` 时，从当前位置读取并推进文件位置。指定非负偏移量时，从文件开头按字节计数，首字节的位置是零。第三次读取跳到偏移量 `12` 处的 `m`。下一次顺序读取仍从 `i` 开始。

| `Offset` | 读到的字节 | 下次顺序读取的位置 |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

保存 `Backend.Submit` 成功返回的令牌，向 `Backend.Poll(completions)` 传入一个非空切片。空闲时轮询返回 `(0, nil)`。如果返回 `(n, nil)`，请先用 `completions[:n]` 中每个结果的 `Completion.Token` 找到对应的请求，再提交其他操作。新操作可能复用这一批中的任何一个令牌。

读取完成前，保持文件打开，不要访问缓冲区。先检查完成记录的 `Err`，读取成功后再从 `Value.Res` 获取实际读取的字节数。[文件操作示例](operation_test.go) · [资源生命周期](agents/INDEX.md)

## 平台支持

支持的架构包括 amd64、arm64、riscv64 和 loong64。默认的 arm64 构建要求 FEAT_LSE2。生产构建和基准测试使用支持 `atomix` 内建函数的 Go 编译器，以便内联原子操作。[编译器发行版](https://github.com/hayabusa-cloud/go/releases)

每个环默认注册 64 MiB 的缓冲区。设置可锁定内存上限（`RLIMIT_MEMLOCK`）时，请将同一账户下所有活跃环的缓冲区和内核队列占用的内存都计算在内。[内存配置示例与基准测试](docs/performance.md#locked-memory)

本项目的设计受到 [sox](https://code.hybscloud.com/sox) 的启发。

## 许可证

[MIT 许可证](LICENSE)。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
