# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Linux 上の Go でネットワークとファイルの非同期 I/O を扱います。

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | **日本語** | [Français](README.fr.md)

## 概要

`urex` は、Linux の `io_uring` を使って TCP、UDP、ファイルの非同期 I/O を処理する Go 向けのランタイムです。

`Runtime` を使うと、1 つのゴルーチンで多くの接続を扱えます。イベントループはカーネルに I/O を依頼し、処理が完了するたびにハンドラーを呼び出します。

標準の TCP API では、個々のイベントを直接処理することも、1 つの接続での読み書きの順序に沿ってプロトコルを記述することもできます。データが届いたり書き込みが完了したりすると、[`EffHandler`](#コールバックからプロトコルへ) がプロトコルの実行を再開します。待機中もイベントループはほかの接続を処理します。テストでは結果を自分で与えれば、[ソケットを使わずに同じプロトコルを検証できます](#ソケットを使わずにプロトコルを試す)。

TCP で送信するデータのバッファを直接管理するには、`ByteStream` または `Framed` を選びます。`TrySend` がレコードを受け付けると、所有権がランタイムに移り、[受領票](#バッファと再試行)が返されます。受領票で、ローカルでの書き込み結果とバッファの解放状況を個別に確認できます。シャットダウン時には、書き込みの失敗が確定した後もカーネルがバッファを使っていることがあります。

ソケットやファイルの I/O を直接制御する場合は、[`Backend`](#io-api-の選び方) がリクエストを受け付けるたびに返すトークンで、リクエストと結果を対応付けます。

[TCP エコーサーバー](#tcp-エコーサーバー) · [検索サービス](#検索サービスを動かす) · [UDP パケット](#tcp-のメッセージと-udp-のパケット) · [ファイルの読み取り](#ファイルを読み取る) · [目的別のサンプル](examples/README.md)

## インストール

サンプルの実行には Go 1.27 以降と、`io_uring` が有効な Linux 6.18 以降が必要です。対応アーキテクチャとロック可能なメモリの上限については、[対応環境](#対応環境)をご覧ください。

同じマシンで端末を 2 つ開き、サーバー用の端末で `echo` モジュールを作成します。

```sh
mkdir echo
cd echo
export GOWORK=off
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## TCP エコーサーバー

`echo` ディレクトリに[サンプルコード全体](examples/echo/README.md#run-the-server)を `main.go` として保存します。以下はエコーサーバーの起動と停止に関わる部分です。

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

`main` が `serve` にコンテキストを渡すので、Ctrl+C でサーバーを停止できます。`serve` の中で `NewEchoHandler(nil)` がエコーハンドラーを作成し、`ListenAndServe` がイベントループを実行します。

**サーバー用の端末**で、`echo` ディレクトリからプログラムを実行します。サーバーはローカルアドレス `127.0.0.1` のポート `9000` で接続を待ちます。この間、端末には何も表示されません。

```sh
go run .
```

**クライアント用の端末**から OpenBSD 版 netcat（`nc`）で接続します。

```sh
nc 127.0.0.1 9000
```

`hello` と入力して Enter を押します。多くの端末では、入力とサーバーからの応答で `hello` が 2 回表示されます。

最初のクライアントは接続したままにします。3 つ目の端末で同じ `nc` コマンドを実行し、`world` と入力して Enter を押します。`world` が返ってくるのは 2 番目のクライアントだけです。サーバー用の端末で Ctrl+C を押すと、両方の接続が閉じます。クライアントがまだ入力を待っていたら、その端末でも Ctrl+C を押してください。

### 接続を処理する流れ

1. クライアントが接続すると、ランタイムは接続を受け入れ、その接続を識別する `Conn` を渡して `HandleAccept` を呼び出します。
2. データが届くと、`HandleData` に同じ `Conn` と、コールバック中だけ有効なバイトスライスが渡されます。エコーハンドラーは、そのデータのコピーを同じ接続で送り返すようランタイムに依頼します。
3. ローカルの書き込みが完了すると、ランタイムは接続と書き込んだバイト数を渡して `HandleWritten` を呼び出します。クライアントはそのまま同じ接続でデータを送り続けられます。

イベントループは同じゴルーチンで両方のクライアントを処理します。ほかのクライアントを待たせないよう、各[コールバック](handler.go)の処理は短くし、ブロックする操作は避けてください。

## バイト列からメッセージへ

TCP では 1 行が複数回に分かれて届くことがあります。たとえば `HandleData` に `"he"`、次に `"llo\n"` が届きます。行数を数えるには、Enter で送信される改行文字（`\n`）を目印にします。

*ミドルウェア*を追加し、バイト列を 1 行ずつまとめてからハンドラーに渡します。`main.go` のインポートに `"fmt"` を追加します。`main` はそのままにして、`serve` の本体だけを置き換えてください。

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

`urex.Apply` は `ServeMux` の前に `splitLines` を配置します。`LineBoundary` が改行を見つけるたびに、マルチプレクサーはその行を登録順に各ハンドラーに渡します。まずカウンターが行数を 1 増やし、次にエコーハンドラーが改行を含む行全体を返します。

2 回目の読み取りで `hello` がそろい、空行も届きます。`bye` の先頭の `"by"` は次の読み取りまで保持されます。

| 今回読み取ったバイト列 | マルチプレクサーに渡す行 | 累計行数 |
|---|---|---|
| `"he"` | まだなし | 0 |
| `"llo\n\nby"` | `"hello\n"` と `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

`go run .` でサーバーを再起動し、`nc 127.0.0.1 9000` で再接続します。`hello`、空行、`bye` の順に送り、3 行とも返ってきたら、サーバー用の端末で Ctrl+C を押します。`lines=3` と表示されます。[行数を数えるサーバー](docs/middleware/README.md#count-and-echo-lines) · [通信フォーマット](docs/middleware/README.md#matching-the-wire-format)

## コールバックからプロトコルへ

行単位に区切る処理ができたので、ハンドラーは 1 行を 1 つのリクエストとして扱えます。次の*プロトコル*は `hello` を `HELLO` に変換して応答を送り、ローカルでの書き込みが完了してから次の行を処理します。

カウンターのために追加した `"fmt"` のインポートがあれば、`main.go` から削除します。`"bytes"` と [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) をインポートし、もう一度 `serve` の本体を置き換えます。

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

`go run .` でサーバーを再起動し、`nc 127.0.0.1 9000` で再接続します。`hello` と `bye` を別々の行で送ります。サーバーは `HELLO` と `BYE` を返し、接続を維持します。Ctrl+C でサーバーを停止します。

`NewEffHandler` に渡した関数は、接続を受け付けるたびに 1 回呼ばれます。戻り値の [`kont.Eff`](https://code.hybscloud.com/kont) が接続 `conn` のプロトコルを表します。

`EffRequestReplyProtocol` は 1 行ごとに `bytes.ToUpper` を 1 回呼び出します。応答を変えるには、自分で定義した `func([]byte) []byte` 型の関数を渡します。空でない応答を返せば処理が続き、`nil` を返せば接続が閉じます。[リクエストと応答の例](examples/request-reply/README.md)

1 回の読み取りで `"hello\nbye\n"` の 2 行がまとめて届くことがあります。プロトコルが `"HELLO\n"` のローカル書き込みの完了を待つ間、`EffHandler` は 2 行目のコピーをキューに入れます。`HandleWritten` がプロトコルを再開すると、次の受信ですぐにそのコピーを使えます。[入力をキューに入れる例](effhandler_internal_test.go)

### ソケットを使わずにプロトコルを試す

接続 `1` の読み取り結果として `"hello\n"` を渡し、送信予定の応答を確認します。次に、改行を含む 6 バイトすべてを書き込んだと伝えます。

[`kont.Reify`](https://code.hybscloud.com/kont) はプロトコルを 1 操作ずつ実行できる式に変換します。[`kont.StepExpr`](https://code.hybscloud.com/kont) は最初の受信まで式を実行します。戻り値の `recv` は*サスペンション*です。保留中の操作と、結果を渡したときに続きから実行する処理を保持します。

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

`Resume` を呼び出すたびに 1 つの結果が渡され、プロトコルが次の操作まで進みます。`send.Op()` で書き込み予定の内容を調べ、次に書き込みに続く操作の型を確認します。

| 呼び出し | プロトコルの次の動作 | 期待する出力 |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | 大文字に変換した応答を用意する。 | `"HELLO\n"` |
| `send.Resume(len(reply))` | 次の行を待つ。 | `urex.RecvDataOp` |

各サスペンションを再開できるのは 1 回だけです。このテストでは `Resume` を呼ぶたびに新しいサスペンションが返ります。応答を 1 回確認してテストを終えるので、`next.Discard()` で次の受信を破棄します。[プロトコルのテスト](protocol_test.go)

### 接続ごとに 1 回だけやり取りする

このプロトコルは最初に読み取ったバイト列をそのまま返し、書き込みが終わると接続を閉じます。行単位に区切らないため、1 行の途中までしか届いていないこともあります。

`main.go` の [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) のインポートは残し、大文字への変換に使った `"bytes"` のインポートがあれば削除します。`serve` の本体を次のコードに置き換えます。

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` が最初に読み取ったバイト列を関数に渡します。`SendThen` はローカルでの書き込みが完了するのを待ってから `PerformClose` を実行します。

`go run .` でサーバーを再起動します。クライアント用の端末から OpenBSD 版 netcat で 1 バイト送ります。

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` は改行を付けずに `x` を送ります。サーバーはその 1 バイトを返して接続を閉じるので、`wc -c` は `1` を表示します。再度実行すると新しい接続が開きます。[一回分を送り返して接続を閉じる](examples/effect-protocol/README.md)

通信する双方の処理を記述する例は、[クライアントとサーバー](examples/client-dual/README.md)と[ローカルセッション](examples/session-workflow/README.md)を参照してください。

## 入力の EOF を受けてから応答する

[送信権限を確認する TCP サーバー](examples/guarded-runtime/README.md#follow-one-reply)では、ちょうど 2 バイトのデータと、それに続く入力の終わり（EOF）を待ちます。クライアントは 16 進表記で `07 35` を送り、送信側だけを閉じて応答を待ちます。

`ByteStream` はデータと EOF を別々に通知します。サーバーは EOF を受け取って長さを確認してから、2 バイト目の各ビットを反転し、`07 ca` を返します。

今度はこの 2 バイトをセンサーの検索キーとして使います。`07 35` に対応する測定値は 42 です。クライアントが測定値ゼロと未登録のキーを区別できるように、サーバーは測定値の前に 1 バイトのステータスを付けます。

### 検索サービスを動かす

1. `echo` の中に `lookup` ディレクトリを作成し、送信権限を確認するサーバーの [`main.go`](examples/guarded-runtime/main.go) と [`reply.go`](examples/guarded-runtime/reply.go) をそこにコピーします。
2. `lookup/reply.go` を開いて `prepareReply` を探します。`worker :=` から無名関数を閉じる `})` までの代入文全体を、[`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess) の 1 行に置き換えます。
3. `lookup/reply.go` の末尾に次のコードを追加します。`ok` が真なら、応答の先頭バイトはゼロで、次のバイトに測定値が入ります。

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

先ほどのサーバーを Ctrl+C で停止します。サーバー用の端末で `echo` ディレクトリから検索サービスを起動し、起動後 1 分以内にクライアントから問い合わせを送ります。

```sh
go run ./lookup -listen 127.0.0.1:9000
```

クライアント用の端末から `printf` でキーを送ります。8 進エスケープの `\007` と `\065` は、16 進表記で `07 35` の 2 バイトになります。OpenBSD 版 netcat の `-N` オプションで入力終了時に送信側を閉じ、`od` で応答を 16 進表示します。[OpenBSD 版 netcat のマニュアル](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

応答 `00 2a` の `00` はキーが登録済みであることを示し、`2a` は測定値 42 の 16 進表記です。

サーバーは 1 回の問い合わせで終了します。別のキーを試すには、再起動してクライアントのコマンドの 2 番目の 8 進エスケープ（`\065`）を変更します。

| 2 番目のエスケープシーケンス | キー | 応答 | 意味 |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | 測定値は 42（16 進数で `2a`）。 |
| `\066` | `07 36` | `00 00` | 測定値はゼロ。 |
| `\067` | `07 37` | `01 00` | キーが存在しない。 |

### 測定値がクライアントに届くまで

キー `07 35` から応答 `00 2a` を返すまでの流れを追います。コードを変更する必要はありません。

#### キーが揃ったことを確認する

`OnData` にキーが何回かに分かれて届くことがあります。2 バイトそろっても、まだ 3 バイト目が続くかもしれません。`OnEnd` が入力の終わりを知らせて初めて、長さが確定します。

[`reply.go`](examples/guarded-runtime/reply.go) の [`tempo.Both`](https://code.hybscloud.com/tempo) は各イベントを 2 つの観測器に渡します。一方はキーとその長さを、もう一方は入力が終わったかどうかを記録します。次の例では 1 バイトずつ 2 回に分けて読み取ります。

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

`Step` は次の状態を返します。`h.Observe()` の結果では、`input.Left` がキーとその長さを保持し、`input.Right` が EOF を受信したかどうかを示します。

| イベント | 受信済みのキー | 入力終了 | 次の処理 |
|---|---|---|---|
| 1 回目の読み取り | `07` | いいえ | 2 バイト目を待つ。 |
| 2 回目の読み取り | `07 35` | いいえ | 長さを確定するために EOF を待つ。 |
| 入力終了（EOF） | `07 35` | はい | 測定値を検索する。 |

`07 35` を 1 回で読み取っても 2 回に分けて読み取っても、サーバーは同じ状態になります。保持するのはキーとその長さ、EOF フラグだけなので、ランタイムは `OnData` から戻るたびに受信したデータを解放できます。

#### 応答を一度だけ用意する

`wireReply.prepareReply` は [sess](https://code.hybscloud.com/sess) で 2 つのローカルな役割を結びます。`front` が `worker` にキーを送り、`worker` が `lookup` を呼んで結果を返します。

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

[`sess.RunExpr`](https://code.hybscloud.com/sess) はこのローカルなやり取りを実行し、`00 2a` を `r.body` に格納します。次はクライアントへの送信です。[`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) がソケットへの書き込みを表し、[`takt.Step`](https://code.hybscloud.com/takt) が書き込みの直前で処理を中断します。サーバーはサスペンションを `pending` に保存します。

大文字に変換する例では、ローカルでの書き込みが完了してから、書き込んだバイト数を渡して送信処理を再開しました。ここでのサスペンションの型は [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont) です。ランタイムが応答を受け付けた時点で受領票を渡して処理を再開し、以降はその受領票で書き込みの進捗を追います。

#### 送信を試みるたびに権限を確認する

応答の内容が決まった後も、クライアントの権限は変わる可能性があります。[イベントループ](examples/guarded-runtime/main.go)が `replyWriter.offer` を呼ぶたびに、`policy.Local` が現在の権限を読み取ります。[`step.Observe`](https://pkg.go.dev/code.hybscloud.com/cove/step#Observe) は権限と保留中の書き込みを新しい `view` にまとめます。`view.PendingIf` で権限を確認できたら、書き込み側は同じゴルーチンですぐに `view` を [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) に渡します。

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

書き込み側は `ByteStream.Borrow` でバッファを借り、応答をコピーし、`Commit` でレコードを確定して `TrySend` に渡します。ランタイムが受け付けると、[takt](https://code.hybscloud.com/takt) が受領票を渡して処理を再開します。サーバーはポーリングのたびに `receipt.Observe()` を呼び、結果と書き込んだバイト数を確認します。

上の例では、サーバーに送信の許可があり、唯一の送信バッファも空いています。[サーバーのテスト](examples/guarded-runtime/reply_test.go)では、バッファが使用中の場合も確認しています。このとき `Borrow` は [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) を返し、サーバーは `pending` を保持します。再試行時には新しい `view` で権限を確認するだけで、測定値を検索し直す必要はありません。

この例では固定の測定値を使っています。実際のセンサーでは、待っている間に測定値が 42 から 43 に上がるかもしれません。再試行に成功すると、サーバーは最初の測定値 42 を表す `00 2a` を送ります。再試行の前に権限が取り消されていれば、サーバーは保留中の書き込みを破棄し、クライアントは応答を受け取らずに EOF を検出します。[権限の変更と再試行](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### 同じ書き込みの権限を 2 回確認する

サーバーを起動せずに許可と拒否の両方を試せます。`reply.go` と同じ場所に `lookup/lookup_test.go` を作成します。`package main` と宣言し、`"fmt"`、[`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo)、[`"code.hybscloud.com/cove/step"`](https://pkg.go.dev/code.hybscloud.com/cove/step) をインポートします。次のコードを `func Example()` の中に記述します。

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

`echo` で `go test -run '^Example$' ./lookup` を実行します。どちらの確認でも応答は `00 2a` です。1 回目は書き込みが許可され、2 回目は拒否されます。権限を確認しても書き込みは保留されたままなので、テストでは 2 回確認してから 1 回だけ破棄できます。

`TrySend` が成功した後で権限が変わっても、その書き込みは取り消せません。1 分の制限時間を過ぎても、サーバーは受領票を返却できるまでポーリングを続けます。

## バッファと再試行

エコーサーバーの入力スライスが有効なのは `HandleData` の実行中だけです。`Runtime.Send` は受け付けたデータをコピーするので、呼び出しから戻れば送信バッファを再利用できます。

`HandleWritten` が通知するのはローカルで書き込んだバイト数です。相手がメッセージを処理し終えたことを確認するには、処理後に確認応答を返すようにします。

`Runtime.Send` と `ByteStream.Borrow` はどちらも [iox](https://code.hybscloud.com/iox) の `ErrWouldBlock` を返すことがあります。どちらが再試行を担当するかは、ランタイムがすでにデータを受け付けたかどうかで決まります。

| 呼び出し | 戻り値 | 次の操作 |
|---|---|---|
| `Runtime.Send` | `nil` | ランタイムは書き込みをキューに入れるか、カーネルに投入しました。完了は `HandleWritten` で確認できます。 |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | データは受け付け済みです。接続が開いている限り、`Poll` がカーネルへの投入を再試行します。自分で再送すると二重に書き込むおそれがあります。 |
| `Runtime.Send` | `ErrSendQueueFull` | コピーする前に送信が拒否されました。`MaxPendingSendBytes` に収まるデータなら、同じ接続で `HandleWritten` が呼ばれた後に再試行し、戻り値を確認します。上限を超える場合は、プロトコルが許す場合に限り分割します。 |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | 書き込み用のバッファはまだ確保できていません。データを保持し、空きができてからもう一度借りてください。 |

エコーサーバーの送信キューが満杯になると、組み込みハンドラーは `HandleData` から戻る前に `ErrSendQueueFull` を引数に `HandleError` を呼びます。この例では `HandleError` が何もしないため、該当するデータは通知なしで破棄されます。独自のハンドラーで再試行する場合は、処理を終える前に、容量に上限を設けた領域にデータをコピーしておきます。

検索サービスでは `ByteStream` を使います。`ByteStream` と `Framed` のどちらを選んでも、`Runtime.Send` は `ErrFramedOnly` を返します。レコードを送るには、`Borrow` で書き込み用のバッファを取得し、データを書き込んでから `Commit` で `Record` を確定します。そのレコードを `TrySend` に渡します。呼び出しが失敗した場合、レコードの所有権は呼び出し側に残ります。条件が整ったら再試行するか、`Record.Return` で返却します。

`TrySend` が成功すると、ランタイムがレコードを引き取り、`Receipt` を返します。ポーリングのたびに `Observe` を呼びます。`Done` が真になると `Err` は確定します。書き込まれたペイロードのバイト数 `Written` は、ランタイムがバッファを使い終えて `Released` が真になるまで増えることがあります。両方が真になったら結果を確認し、書き込みが失敗した場合も `Receipt.Return` を 1 回呼び出してレコードのスロットを解放します。[送信の受領票](docs/native.md#output) · [書き込みの再試行](agents/skills/retry-a-write.md)

## プレイヤーをルームに割り当てる

ローカルでの書き込みが成功しても、クライアントに応答が届かないことがあります。[ルームサービス](examples/match/README.md)では、[`dispatch`](dispatch/example_test.go) がリクエストのコードやパスからアクションを選びます。[`lobby`](lobby) はプレイヤーへの席の割り当てを試み、拒否した場合も含めて判定を記録します。プレイヤーが同じ有効なセッションで直前のリクエストを再送し、再び認可されると、サーバーは最初の判定を返します。

[`lobby.NewWithPolicy`](lobby/example_test.go) で、参加可能なルームのうち人数が最も少ないルームを優先するなど、割り当て方を指定できます。

誰も移動しなくても、ルームに参加するだけで、どのプレイヤーから誰が見えるかが変わることがあります。[`interest`](interest/examples/scene/README.md) はプレイヤーごとに見える範囲を計算します。[二つの TCP ループでリクエストを追う](examples/lobbytcp/README.md) · [プレイヤーごとの見え方を比べる](examples/roomview/README.md)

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

プレイヤーがシーケンス番号 1、コード `0x2101` で参加を申し込んだとします。サーバーは `PoolFull` を返しますが、応答が届かないうちに席が 1 つ空きました。クライアントは同じセッションが有効な間に、同じ操作を表すパス `/match/fill` で直前のリクエストを再送します。プレイヤーに引き続き権限があれば、サーバーは最初の判定 `PoolFull` を返します。シーケンス番号 2 の新しいリクエストなら、空いた席に着けます。[リクエストの同一性](examples/match/README.md#retry-under-another-name)

<a name="design-principles"></a>

## I/O API の選び方

エコーサーバーでは `ListenAndServe` が `Runtime` のイベントループを実行し、検索サービスでは `Poll` を直接呼びます。どちらも [Proactor パターン](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)に従い、先に操作を依頼し、後から結果を処理します。この結果を *完了通知* と呼びます。

| API | 使い方 |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | 接続、パケット、タイマーをコールバックで処理します。受け入れたソケットはランタイムが管理します。 |
| [`Backend`](agents/surfaces/backend.md) | ファイルの読み取りなどを 1 件ずつ依頼し、トークンを使って完了通知を元の操作と対応付けます。 |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | I/O が完了したら、[`takt.Loop`](https://code.hybscloud.com/takt) に中断中の計算を再開させます。[実行例](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | リスナーへの接続など、繰り返し発生するイベントを一度の購読で受け取ります。 |

### 自分でループを動かす

ループを自分で設定するには、`NewRuntime` でランタイムを作成し、`Listen` でリスナーを追加して `Run` を呼びます。TCP クライアントでは `Connect` で接続を開始し、`HandleConnect` から最初のリクエストを送ります。標準の TCP ハンドラー API では、`RegisterTimer` で定期的に `HandleTicked` を呼び出し、リクエスト数の報告などに使えます。

アプリケーションにすでにイベントループがある場合は、最初に `Start` を 1 回呼び、ループが 1 周するたびに `Poll` を呼びます。処理する仕事がなく `Poll` が [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) を返したら、ほかの処理をするか、少し待ってから再度ポーリングします。終了時には同じゴルーチンで `Shutdown` を呼びます。`ErrDrainTimeout` が返ったら、後で同じゴルーチンから `Shutdown` を再度呼び出してください。[手動ポーリング](examples/discard/README.md) · [接続ポリシー](docs/policy.md)

### TCP のメッセージと UDP のパケット

検索サービスではプロトコルが独自のデータ形式を定めているため、`ByteStream` を使います。長さを先頭に付けたメッセージには `Framed` が使えます。`framer.BinaryStream` 形式でペイロードの前に長さを付けるので、受信側はメッセージの境界を識別できます。どちらの API でも、クライアントが書き込みを終えた後にサーバーが応答を返せます。[フレームの送受信](examples/native-framed/README.md) · [バイトストリーム](docs/transports.md#raw-streams)

UDP ではデータグラムの境界が保たれるので、センサーは 1 データグラムにつき 1 つの測定値を送れます。`DatagramOptions.OnPacket` の引数 `view` は、コールバック中だけ借用できる `PacketView` です。`view.Bytes()` を完全な測定値として扱う前に、`view.Info().Truncated` を確認してください。送信元のアドレスは `view.Info().Peer` で取得できます。パケットを保持するには、コールバック内で `Retain` を呼び、使い終わったら `Return` で返却します。

`NewDatagrams` でパケットハンドラーを作成し、ランタイムを作成する前にその `Middleware()` を組み込みます。次に、アドレスにバインドした UDP ソケットのファイルディスクリプタを `BindFD` に渡します。成功するとランタイムがソケットの所有権を引き継ぎます。失敗した場合は呼び出し側が引き続きディスクリプタを所有します。[UDP の設定](docs/transports.md#addressed-datagrams) · [パケットの送受信](examples/README.md#observe-packet-boundaries)

### ファイルを読み取る

ファイルの読み取りは `Backend` に直接依頼できます。たとえば、ファイルを順番に読みながら、ときどき先のデータを確認したいとします。オフセットを指定して読み取れば、現在の読み取り位置は変わりません。

`abcdefghijklmnop` と書かれたファイルを先頭から読みます。4 バイトのバッファを使い、`ReadOp` を 1 件ずつ送信します。`Offset` が `-1` なら現在位置から読み、読んだ分だけ位置を進めます。非負の値なら、ファイルの先頭を 0 としてバイト単位で位置を指定します。3 回目はオフセット `12` の `m` から先読みします。その後の順次読み取りは `i` から始まります。

| `Offset` | 読み取ったバイト列 | 次に順次読み取りを始める位置 |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

`Backend.Submit` が成功したら、返されたトークンを保存します。`Backend.Poll(completions)` には空でないスライスを渡します。完了通知がなければ `(0, nil)` が返ります。`(n, nil)` が返ったら、新しい操作を依頼する前に `completions[:n]` のすべての `Completion.Token` を元のリクエストと対応付けます。次の操作で、今回受け取ったどのトークンも再利用される可能性があります。

読み取りが完了するまではファイルを開いたままにし、バッファには触れずに待ちます。完了結果の `Err` を確認し、成功したら `Value.Res` から読み取ったバイト数を取得します。[ファイル操作の例](operation_test.go) · [リソースの有効期間](agents/INDEX.md)

## 対応環境

対応アーキテクチャは amd64、arm64、riscv64、loong64 です。arm64 のデフォルトビルドには FEAT_LSE2 が必要です。本番用ビルドとベンチマークには、`atomix` の組み込み関数でアトミック操作をインライン化する Go コンパイラを使用します。[コンパイラのリリース](https://github.com/hayabusa-cloud/go/releases)

デフォルトでは、リングごとに 64 MiB のバッファを登録します。ロック可能なメモリの上限（`RLIMIT_MEMLOCK`）は、同じアカウントで同時に使うすべてのリングのバッファとカーネルのキューが収まるように設定してください。[メモリの設定例とベンチマーク](docs/performance.md#locked-memory)

本プロジェクトは [sox](https://code.hybscloud.com/sox) に着想を得ています。

## ライセンス

[MIT ライセンス](LICENSE)。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
