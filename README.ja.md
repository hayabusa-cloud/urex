# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Linux 上の Go でネットワークとファイルの非同期 I/O を扱います。

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | **日本語** | [Français](README.fr.md)

## 概要

Go パッケージ `urex` は、Linux の `io_uring` を使って TCP や UDP のサービスを構築し、非同期ファイル I/O を行うためのライブラリです。

1 行に一つのコマンドを受け取るサーバーを考えてみましょう。あるクライアントはコマンドを途中まで送信し、別のクライアントは応答を待っています。そこへ新しいクライアントが接続してきました。この三つの接続を一つのゴルーチンで処理できます。ゴルーチンが動かす `Runtime` のイベントループは、カーネルに I/O を依頼し、処理が完了するたびに対応するハンドラーを呼び出します。

まずは、受け取ったバイト列をそのまま送り返すエコーハンドラーを用意します。次に、ミドルウェアを加えてバイト列を 1 行ずつ切り出し、接続ごとにコマンドを一つずつ処理して応答するプロトコルを定義します。どの段階でも同じイベントループを使えます。

センサーのキーが何回かに分かれて届くことも、サーバーが送信を待つ間に測定値が変わることもあります。[検索サービス](#検索サービスを動かす)では、サーバーは [tempo](https://code.hybscloud.com/tempo) でリクエストがそろったことを確認し、測定値を一度だけ検索します。すぐに送信できない場合は、[kont](https://code.hybscloud.com/kont) で元の測定値を書き込む処理を保留します。送信を試みるたびに、クライアントがその値を受け取る権限をまだ持っているかを [cove](https://code.hybscloud.com/cove) で確認します。

ファイルやソケットの個々の操作を直接制御するには、[`Backend`](#io-api-の選び方) を使います。

[TCP エコーサーバー](#tcp-エコーサーバー) · [UDP パケット](#tcp-のメッセージと-udp-のパケット) · [ファイルの読み取り](#ファイルを読み取る) · [目的別のサンプル](examples/README.md)

## インストール

サンプルの実行には Go 1.27 以降と、`io_uring` が有効な Linux 6.18 以降が必要です。対応アーキテクチャとロック可能なメモリの上限については、[対応環境](#対応環境)をご覧ください。

既存の Go モジュールを使う場合は、`go get code.hybscloud.com/urex` を実行します。最初から試す場合は、同じマシンで端末を 2 つ開きます。1 つ目はサーバー用、2 つ目はクライアント用です。まずサーバー用の端末で、例を試すためのモジュールを作成します。

```sh
mkdir echo
cd echo
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## TCP エコーサーバー

エコーサーバーは入力した内容をそのまま返します。`echo` ディレクトリに、インポート部分も含めて[プログラム全体](examples/echo/README.md#run-the-server)をコピーし、`main.go` として保存します。中心となるのが次の 2 つの関数です。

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

`main` が `serve` にコンテキストを渡すので、Ctrl+C でサーバーを停止できます。`NewEchoHandler(nil)` と書くと、`ListenAndServe` がランタイムを作成し、ハンドラーをそのランタイムに結び付けます。

**サーバー用の端末** — `echo` ディレクトリでプログラムを実行します。自分のマシン（`127.0.0.1`）のポート `9000` で接続を待ちます。この間、端末には何も表示されません。

```sh
go run .
```

**クライアント用の端末** — TCP クライアントには OpenBSD 版 netcat（`nc`）を使います。入力した内容をサーバーに送り、返ってきた応答を表示します。

```sh
nc 127.0.0.1 9000
```

`hello` と入力して Enter キーを押します。通常の端末では `hello` が 2 行表示されます。1 行目は自分の入力、2 行目はサーバーからの応答です。

この接続を開いたまま、3 つ目の端末で同じ `nc` コマンドを実行し、`world` と入力して Enter キーを押します。`world` が返るのは新しいクライアントだけです。サーバー用の端末で Ctrl+C を押すと、両方の接続が閉じます。クライアント側で `nc` がまだ入力を待っている場合は、その端末でも Ctrl+C を押してください。

### 接続を処理する流れ

1. クライアントが接続すると、ランタイムは接続を受け入れ、その接続を識別する `Conn` を渡して `HandleAccept` を呼び出します。
2. データが届くと、`HandleData` に同じ `Conn` とバイトスライスが渡されます。エコーハンドラーは両方を `Runtime.Send` に渡して処理を終えます。イベントループはほかのクライアントの処理に移れます。
3. ローカルの書き込みが完了すると、ランタイムは接続と書き込んだバイト数を渡して `HandleWritten` を呼び出します。クライアントはそのまま同じ接続でデータを送り続けられます。

イベントループはコールバックを 1 つずつ実行します。ほかのクライアントの処理も進むように、各コールバックでの処理は短く保ちます。[ハンドラーが受け取るイベント](handler.go)

## バイト列からメッセージへ

クライアントが送った行数を数えてみましょう。`HandleData` の呼び出し回数を数えると、TCP から読み取った回数が分かります。最初に `"he"` だけが届き、次に `"llo\n"` が届くこともあります。この場合、2 回分を合わせて 1 行です。`\n` は Enter キーで送る改行を表します。

そこで、ソケットとハンドラーの間に、行を組み立てるミドルウェアを挟みます。`main.go` に `"fmt"` のインポートを追加します。`main` と `serve` の関数宣言はそのままに、`serve` の本体だけを次のコードに置き換えます。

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

`splitLines` は `LineBoundary` が改行を見つけるまでバイト列を蓄えます。`urex.Apply` でこの処理を `ServeMux` の前に置きます。ハンドラーは登録順に呼び出されるので、1 行そろうたびにカウンターが増え、次にエコーハンドラーが改行を含む行全体を返します。

`hello`、空行、`bye` を送ったときの読み取り方の一例です。2 回目の読み取りで `hello` がそろい、空行も届きます。残った `"by"` は次の読み取りまで保持されます。

| 今回読み取ったバイト列 | マルチプレクサーに渡す行 | 累計行数 |
|---|---|---|
| `"he"` | まだなし | 0 |
| `"llo\n\nby"` | `"hello\n"` と `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

もう一度 `go run .` を実行し、`nc 127.0.0.1 9000` で再接続します。`hello` と入力して Enter キーを押し、もう一度 Enter キーを押して空行を送ります。最後に `bye` と入力して Enter キーを押します。3 行とも返ってきたら、サーバー用の端末で Ctrl+C を押します。その端末に `lines=3` と表示されます。クライアントがまだ入力を待っていたら、そちらの端末でも Ctrl+C を押します。[行数を数えるサーバー](docs/middleware/README.md#count-and-echo-lines) · [通信フォーマット](docs/middleware/README.md#matching-the-wire-format)

## コールバックからプロトコルへ

今度は 1 行を 1 件のリクエストとして扱います。サーバーは `hello` を `HELLO` に変換して返し、次の行を待ちます。この一連の手順がプロトコルです。行を組み立てる処理はそのまま使い、1 行ごとの処理を変えます。

カウンターのために追加した `"fmt"` のインポートがあれば、`main.go` から削除します。`"bytes"` と [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) をインポートし、もう一度 `serve` の本体を置き換えます。

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

`go run .` でサーバーを再起動し、`nc 127.0.0.1 9000` で再接続します。`hello` と `bye` を入力し、それぞれの行末で Enter キーを押します。接続を開いたままにして、`HELLO` と `BYE` を受け取ります。`bye` も普通のリクエストです。試し終わったらサーバーの端末で Ctrl+C を押し、クライアントがまだ入力を待っていればそちらでも Ctrl+C を押します。

`EffRequestReplyProtocol` は 1 行受け取るたびに `bytes.ToUpper` で変換し、結果を送って次の行を待ちます。`func([]byte) []byte` 型の関数を自分で用意すれば、応答の内容を変えられます。[リクエストと応答の例](examples/request-reply/README.md)

`NewEffHandler` は接続ごとにこの関数を 1 回呼び出します。`conn` はクライアントの接続を識別します。関数が返す [`kont.Eff`](https://code.hybscloud.com/kont) は次に行う操作を表します。ある接続が I/O を待つ間、ループはほかの接続を処理できます。

1 回の読み取りで `"hello\nbye\n"` の 2 行がまとめて届くこともあります。ローカルで `"HELLO\n"` の書き込みが完了する前に 2 行目が届くと、`EffHandler` はそのコピーをキューに入れます。`HandleWritten` がプロトコルの実行を再開すると、次の受信でその行をすぐに取り出せます。[入力をキューに入れる例](effhandler_internal_test.go)

### ソケットを使わずにプロトコルを試す

テストではランタイムの役割を自分で引き受けられます。プロトコルに `"hello\n"` を渡し、送信しようとしている応答を確認してから、6 バイトすべてを書き込んだと伝えます。最後の 1 バイトは改行です。接続の識別子には仮に `1` を使います。

[`kont.Reify`](https://code.hybscloud.com/kont) はプロトコルを 1 操作ずつ実行できる式に変換します。[`kont.StepExpr`](https://code.hybscloud.com/kont) は最初の受信まで進んで停止します。戻り値の `recv` は、結果を待っている操作と、結果を渡した後に実行する処理を保持します。これをサスペンションと呼びます。

`main.go` と同じディレクトリに `protocol_test.go` を作成します。`package main` と宣言し、`"bytes"`、`"fmt"`、[`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont)、`"code.hybscloud.com/urex"` をインポートします。次のコードを `func Example()` の中に記述します。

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

`echo` で `go test -run '^Example$' .` を実行します。Go は出力された 2 行を `// Output:` コメントと照合します。一致すれば `ok` と表示されます。

最初の `Resume` でクライアントが送るバイト列を渡します。`send.Op()` で書き込みの内容を確認できます。2 回目の `Resume` では書き込んだバイト数を渡します。最後に次の操作の型を表示して、サーバーが再び受信を待っていることを確認します。

| 呼び出し | プロトコルの次の動作 | 期待する出力 |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | 大文字に変換した応答を用意する。 | `"HELLO\n"` |
| `send.Resume(len(reply))` | 次の行を待つ。 | `urex.RecvDataOp` |

各サスペンションを再開できるのは 1 回だけです。この例では `Resume` を呼ぶたびに新しいサスペンションが返ります。テストは応答を 1 回確認して終わるので、`next.Discard()` で次の受信を破棄します。[プロトコルのテスト](protocol_test.go)

### 接続ごとに 1 回だけやり取りする

1 回の応答で接続を閉じるには、書き込み後の処理をプロトコルに指定します。この例では最初の読み取りで得たバイト列をそのまま返します。1 行の途中までしか届いていない場合もあります。

`main.go` の [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) のインポートは残し、大文字への変換に使った `"bytes"` のインポートがあれば削除します。`serve` の本体を次のコードに置き換えます。

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` が受信したバイト列を関数に渡します。`SendThen` はローカルでの書き込みが完了するのを待ってから `PerformClose` を実行します。

`go run .` でサーバーを再起動します。クライアント用の端末から OpenBSD 版 netcat で 1 バイト送ります。

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` は改行を付けずに `x` を 1 バイトだけ送ります。サーバーはそのバイトを返して接続を閉じます。応答が終わると、`wc -c` が受け取ったバイト数 `1` を表示します。コマンドをもう一度実行すると、サーバーが引き続き新しい接続を受け付けることを確認できます。[一回分を送り返して接続を閉じる](examples/effect-protocol/README.md)

同じ方法で、通信する双方の処理を記述できます。[クライアントとサーバー](examples/client-dual/README.md) · [ローカルセッション](examples/session-workflow/README.md)

<a name="design-principles"></a>

## I/O API の選び方

ここまでは `ListenAndServe` にイベントループの実行を任せてきました。`urex` は [Proactor パターン](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)に従い、先に操作を依頼し、後からその結果を処理します。この結果を *完了通知* と呼びます。アプリケーションに合った受け取り方を選べます。

| API | 使い方 |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | 接続、パケット、タイマーをコールバックで処理します。受け入れたソケットはランタイムが管理します。 |
| [`Backend`](agents/surfaces/backend.md) | ファイルの読み取りなどを 1 件ずつ依頼し、トークンを使って完了通知を元の操作と対応付けます。 |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | I/O が完了したら、[`takt.Loop`](https://code.hybscloud.com/takt) に中断中の計算を再開させます。[実行例](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | リスナーへの接続など、繰り返し発生するイベントを一度の購読で受け取ります。 |

### 自分でループを動かす

`NewRuntime` でランタイムを作成し、`Listen` でリスナーを追加して `Run` でループを動かします。TCP クライアントでは `Connect` で接続を開始し、`HandleConnect` で最初のリクエストを送れます。デフォルトの TCP ハンドラー API では、`RegisterTimer` で定期的に `HandleTicked` を呼び出すように設定し、リクエスト数などを報告できます。

アプリケーションにすでにイベントループがある場合は、最初に `Start` を 1 回呼び、ループの各反復で `Poll` を呼びます。処理する仕事がなく `Poll` が [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) を返したら、ほかの処理をするか、少し待ってから再度ポーリングします。終了時には同じゴルーチンで `Shutdown` を呼びます。[手動ポーリング](examples/discard/README.md) · [接続ポリシー](docs/policy.md)

### TCP のメッセージと UDP のパケット

TCP でバイナリメッセージを送るとき、`Framed` は `framer.BinaryStream` 形式で各ペイロードの先頭に長さを付けます。受信側はこれを使ってメッセージの区切りを判別できます。独自の符号化方式を使うプロトコルでは、`ByteStream` でバイト列を直接扱えます。どちらの場合も、クライアントが送信を終えた後にサーバーから応答できます。[フレームの送受信](examples/native-framed/README.md) · [バイトストリーム](docs/transports.md#raw-streams)

センサーから UDP で 1 パケットにつき一つの測定値を送る例を考えてみましょう。データグラムごとに境界と送信元アドレスがわかります。`DatagramOptions.OnPacket` が受け取る `PacketView` 型の引数を `view` とすると、`view.Bytes()` でペイロードを読み、`view.Info().Peer` で送信元を特定できます。コールバックを抜けた後もパケットが必要な場合は、`Retain` で保持し、使い終えたら `Return` で返却します。

`NewDatagrams` でパケットハンドラーを作成し、ランタイムを作成する前にその `Middleware()` を組み込みます。次に、アドレスにバインドした UDP ソケットを `BindFD` に渡します。成功するとランタイムがソケットを管理します。[UDP の設定](docs/transports.md#addressed-datagrams) · [パケットの送受信](examples/README.md#observe-packet-boundaries)

### ファイルを読み取る

ファイルを順に読み進めながら、ときどき少し先の内容を確認したいとします。`Backend` なら、読み進めている位置を変えずに指定した位置のデータを読み取れます。

`abcdefghijklmnop` と書かれたファイルを先頭から読みます。4 バイトのバッファを使い、`ReadOp` を 1 件ずつ送信します。`Offset` が `-1` なら現在位置から読み、読んだ分だけ位置を進めます。非負の値なら、ファイルの先頭を 0 としてバイト単位で位置を指定します。3 回目はオフセット `12` の `m` から先読みします。その後の順次読み取りは `i` から始まります。

| `Offset` | 読み取ったバイト列 | 次に順次読み取りを始める位置 |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

`Backend.Submit` が成功したら、返されたトークンを保存します。`Backend.Poll(completions)` には長さが 1 以上のスライスを渡します。処理するものがなければ `(0, nil)` が返ります。戻り値が `(n, nil)` のときは、`completions[:n]` から `Completion.Token` が保存したトークンと一致する結果を探します。

読み取りが完了するまではファイルを開いたままにし、バッファには触れずに待ちます。完了結果の `Err` を確認し、成功したら `Value.Res` から読み取ったバイト数を取得します。[ファイル操作の例](operation_test.go) · [リソースの有効期間](agents/INDEX.md)

## 入力の EOF を受けてから応答する

行単位で処理するサーバーは、改行でリクエストの終わりを判断します。[送信権限を確認する TCP サーバー](examples/guarded-runtime/README.md#follow-one-reply)は、ちょうど 2 バイトのデータと、それに続く入力の終わり（EOF）を待ちます。クライアントは 16 進表記で `07 35` の 2 バイトを送り、送信側だけを閉じて応答を待ちます。`ByteStream` はデータと EOF を別々に通知します。サーバーは長さを確認してから、2 バイト目の各ビットを反転し、`07 ca` を返します。

今度は同じ 2 バイトでセンサーを識別します。キー `07 35` に対して返したい測定値は 42 です。測定値がゼロの場合と未知のセンサーを区別できるように、応答には状態と測定値に 1 バイトずつ使います。

### 検索サービスを動かす

1. `echo` の中に `lookup` ディレクトリを作成します。送信権限を確認するサーバーの [`main.go`](examples/guarded-runtime/main.go) と [`reply.go`](examples/guarded-runtime/reply.go) をそこにコピーします。エコーサーバーの `main.go` は元の場所に残します。
2. `lookup/reply.go` を開いて `prepareReply` を探します。`worker :=` から無名関数を閉じる `})` までの代入文全体を、[`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess) の 1 行に置き換えます。
3. `lookup/reply.go` の末尾に、既存の関数の外で次のコードを追加します。マップには 2 件の測定値が入っています。`ok` が真なら応答の先頭バイトはゼロになり、2 バイト目に測定値が入ります。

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

先ほどのサーバーを Ctrl+C で停止します。サーバー用の端末で `echo` ディレクトリから検索サービスを起動します。

```sh
go run ./lookup -listen 127.0.0.1:9000
```

クライアント用の端末で次のコマンドを実行します。`printf` は 8 進数のエスケープシーケンス `\007` と `\065` を読み取り、16 進数で `07 35` と表す 2 バイトを送ります。OpenBSD 版 netcat の `-N` は送信側を閉じ、キーを送り終えたことをサーバーに知らせます。`od` は応答を 16 進数で表示します。[OpenBSD 版 netcat のマニュアル](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

`00 2a` と表示されます。先頭の `00` はキーが見つかったことを示します。次の `2a` は 42 の 16 進表記です。

サーバーは 1 件の問い合わせを処理して終了します。次の表の各行を試すたびにサーバーを起動し直し、クライアントのコマンドで 2 つ目の 8 進エスケープ（`\065`）だけを変えます。毎回新しい接続を使います。

| 2 番目のエスケープシーケンス | キー | 応答 | 意味 |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | 測定値は 42（16 進数で `2a`）。 |
| `\066` | `07 36` | `00 00` | 測定値はゼロ。 |
| `\067` | `07 37` | `01 00` | キーが存在しない。 |

### 測定値がクライアントに届くまで

これで検索サービスに必要な変更は完了です。次の 3 つのコード片で、`07 35` の最初のバイトを受け取ってから `00 2a` を返すまでの流れを追います。

#### キーが揃ったことを確認する

最初の読み取りで届くのは 1 バイトだけかもしれません。2 バイトそろっても、3 バイト目が続くかどうかを確認する必要があります。`OnData` は受信したバイト列を、`OnEnd` は入力の終わりを通知します。[`reply.go`](examples/guarded-runtime/reply.go) の [`tempo.Both`](https://code.hybscloud.com/tempo) は各イベントを 2 つの観測器に渡します。一方はキーを、もう一方はクライアントが書き込みを終えたかどうかを記録します。次のコードで 2 回に分けて届くリクエストを再現できます。

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

`Step` は毎回、次の状態を返します。`h.Observe()` で両方の観測結果をまとめて取得できます。次の例の `input.Left` はキーとその長さを保持し、`input.Right` は入力が終わったかどうかを示します。

| イベント | 受信済みのキー | 入力終了 | 次の処理 |
|---|---|---|---|
| 1 回目の読み取り | `07` | いいえ | 2 バイト目を待つ。 |
| 2 回目の読み取り | `07 35` | いいえ | 長さを確定するために EOF を待つ。 |
| 入力終了（EOF） | `07 35` | はい | 測定値を検索する。 |

`07 35` を一度に受け取っても、1 バイトずつ受け取っても、観測結果は同じです。サーバーが保持するのはキーとその長さ、EOF の有無だけです。`OnData` から戻るたびに、ランタイムはその入力チャンクを解放できます。

#### 応答を一度だけ用意する

`wireReply.prepareReply` の `front` と `worker` は同じ Go プログラムの一部です。[sess](https://code.hybscloud.com/sess) を使い、ローカルで値をやり取りします。`front` はキーを送り、応答を待ちます。`worker` はキーを受け取って `lookup` を呼び出し、結果を返します。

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

[`sess.RunExpr`](https://code.hybscloud.com/sess) がこのやり取りを実行し、`00 2a` を `r.body` に格納します。クライアントはまだ応答を待っています。[`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) はソケットへの書き込みを表し、[`takt.Step`](https://code.hybscloud.com/takt) は書き込みの直前で停止します。サーバーはこの処理を `pending` に保存します。

大文字に変換する例では、バイト数を渡して送信処理を再開しました。ここで書き込みを保留している中断値の型は [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont) です。ランタイムが応答を受け付けると、受領票を渡して処理を再開します。

#### 送信を試みるたびに権限を確認する

測定値は確定していますが、クライアントの権限は変わる可能性があります。[イベントループ](examples/guarded-runtime/main.go)が `replyWriter.offer` を呼ぶたびに、`policy.Local` が現在の権限を読み取ります。権限があれば、[`cove.CheckSuspensionExpr`](https://code.hybscloud.com/cove) は権限と保留中の書き込みを `view` にまとめます。書き込み側は同じゴルーチンですぐに `view` を [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) に渡します。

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

書き込み側は `ByteStream.Borrow` でバッファを借り、応答をコピーし、`Commit` でレコードを確定して `TrySend` に渡します。レコードが受け付けられると、[takt](https://code.hybscloud.com/takt) が受領票を渡して処理を再開します。サーバーはポーリングの際に `receipt.Observe()` を呼び出し、書き込みの結果とバイト数を確認します。

唯一の送信バッファが使用中なら、`Borrow` は [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) を返します。サーバーは `pending` を保持し、次の試行で権限を確認し直します。許可されれば、測定値を検索し直すことなく、同じ書き込みに対して新たな `view` を取得できます。

待っている間に測定値が 42 から 43 に上がったとします。送信権限が有効なら、クライアントは最初の値 42 を表す `00 2a` を受け取ります。再試行の前に権限が取り消されていれば、サーバーは保留中の書き込みを破棄し、クライアントには EOF だけが返ります。 [権限の変更と再試行](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### 同じ書き込みの権限を 2 回確認する

サーバーを起動せずに許可と拒否の両方を試せます。`reply.go` と同じ場所に `lookup/lookup_test.go` を作成します。`package main` と宣言し、`"fmt"`、[`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo)、[`"code.hybscloud.com/cove"`](https://code.hybscloud.com/cove) をインポートします。次のコードを `func Example()` の中に記述します。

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

`echo` で `go test -run '^Example$' ./lookup` を実行します。1 回目の確認では書き込みを許可し、2 回目には拒否します。どちらの応答も `00 2a` です。権限を確認しても書き込みは保留されたままなので、2 回確認して最後に 1 回だけ破棄できます。サーバーでは `TrySend` が成功すると、レコードがランタイムに渡ります。その後で権限を取り消しても書き込みは撤回できません。

## プレイヤーをルームに割り当てる

[ルームサービス](examples/match/README.md)は、これらの API を使ったアプリケーションの例です。プレイヤーが指定したプール内のルームへの参加を申し込むと、[`dispatch`](dispatch/example_test.go) がリクエストのコードやパスからアクションを選び、[`lobby`](lobby) がルームを選んで割り当てを記録します。

[`lobby.NewWithPolicy`](lobby/example_test.go) で割り当て方を指定できます。たとえば、参加可能なルームの中で人数が最も少ないルームを優先できます。

誰も移動しなくても、ルームに参加するだけで、どのプレイヤーから誰が見えるかが変わることがあります。[`interest`](interest/examples/scene/README.md) はプレイヤーごとに見える範囲を計算します。[二つの TCP ループでリクエストを追う](examples/lobbytcp/README.md) · [プレイヤーごとの見え方を比べる](examples/testdata/roomview/README.md)

### 招待が必要になる条件

最初のプレイヤーは自由に参加できます。ロビー内のどこかのルームに 1 人でも着席している間は、新たに参加するには招待が必要です。[`ExampleRequireEffects`](lobby/example_test.go) ではプレイヤー 9 だけが招待されています。

| プレイヤー | 申し込み前の着席人数 | 招待の確認 | 出力 |
|---|---|---|---|
| 7 | 0 | 省略 | `7 true` |
| 8 | 1 | 招待なし | `8 false` |
| 9 | 1 | 招待あり | `9 true` |

プレイヤー 8 は着席できなかったので、プレイヤー 9 が参加を申し込む時点でも着席人数は 1 人です。

`lobby.History` は [tempo](https://code.hybscloud.com/tempo) を使い、入退室が確定するたびに着席人数を更新します。[kont](https://code.hybscloud.com/kont) の式はこの人数を読み取り、1 人以上なら招待の有無を問い合わせます。ハンドラーは問い合わせと割り当て候補を組にした [`cove.View`](https://code.hybscloud.com/cove) を受け取り、プレイヤーの ID を確認します。

### 応答が届かず再試行するとき

リクエスト 1 がコード `0x2101` を使い、サーバーが `PoolFull` を返したとします。その応答が届かない間に席が一つ空きました。クライアントは同じ操作を表すパス `/match/fill` でリクエスト 1 を再試行できます。プレイヤーに引き続き権限があれば、同じセッションには最初の判定 `PoolFull` が返ります。シーケンス番号 2 の新しいリクエストなら、空いた席に着けます。[リクエストの同一性](examples/match/README.md#retry-under-another-name)

## バッファと再試行

`HandleData` に渡される入力スライスが有効なのは、コールバックから戻るまでです。空でないバイト列を TCP で送るとき、`Runtime.Send` は受け付けたデータをコピーするので、呼び出しから戻れば自分の送信バッファを再利用できます。

`HandleWritten` でローカルに書き込んだバイト数を集計できます。相手がメッセージを処理し終えたことまで知りたい場合は、処理後に確認応答を返すようにします。

[iox](https://code.hybscloud.com/iox) の `ErrWouldBlock` は、処理を進めるには待つ必要があることを示します。誰が再試行するかは、呼び出し時にデータがすでに受け付けられたかどうかで決まります。

| 呼び出し | 戻り値 | 次の操作 |
|---|---|---|
| `Runtime.Send` | `nil` | ランタイムは書き込みをキューに入れるか、カーネルに投入しました。完了は `HandleWritten` で確認できます。 |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | データは受け付け済みです。接続が開いている限り、`Poll` がカーネルへの投入を再試行します。自分で再送すると二重に書き込むおそれがあります。 |
| `Runtime.Send` | `ErrSendQueueFull` | コピーする前に送信が拒否されました。`MaxPendingSendBytes` に収まるデータなら、同じ接続で `HandleWritten` が呼ばれた後に再試行し、戻り値を確認します。上限を超える場合は分割します。 |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | 書き込み用のバッファはまだ確保できていません。データを保持し、空きができてからもう一度借りてください。 |

組み込みのエコーハンドラーは、`ErrSendQueueFull` を `HandleError` に報告し、そのデータを破棄します。独自のハンドラーで再試行する場合は、`HandleData` から戻る前に、容量に上限を設けた領域にデータをコピーしておきます。

`ByteStream` と `Framed` では、`Borrow` で書き込み用のバッファを取得し、データを書き込んでから `Commit` で `Record` を確定します。`TrySend` が失敗した場合、レコードの所有権は呼び出し側に残ります。条件が整ったら再試行するか、`Record.Return` で返却します。

`TrySend` が成功すると、ランタイムがレコードを引き取り、`Receipt` を返します。ポーリングのたびに `Observe` を呼びます。`Done` と `Released` が両方とも真になったら、最終結果の `Err` と書き込まれたペイロードのバイト数 `Written` を確認します。書き込みが失敗した場合も `Receipt.Return` を呼びます。[送信の受領票](docs/native.md#output) · [書き込みの再試行](agents/skills/retry-a-write.md)

## 対応環境

対応アーキテクチャは amd64、arm64、riscv64、loong64 です。arm64 のデフォルトビルドには FEAT_LSE2 が必要です。本番用ビルドとベンチマークには、`atomix` の組み込み関数でアトミック操作をインライン化する Go コンパイラを使用します。[コンパイラのリリース](https://github.com/hayabusa-cloud/go/releases)

デフォルトでは、リングごとに 64 MiB のバッファを登録します。ロック可能なメモリの上限（`RLIMIT_MEMLOCK`）は、同じアカウントで同時に使うすべてのリングのバッファとカーネルのキューが収まるように設定してください。[メモリの設定例とベンチマーク](docs/performance.md#locked-memory)

本プロジェクトは [sox](https://code.hybscloud.com/sox) に着想を得ています。

## ライセンス

[MIT ライセンス](LICENSE)。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
