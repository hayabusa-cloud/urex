# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | **日本語** | [Français](README.fr.md)

`urex` は、Linux 上で非同期ネットワーク I/O を扱う Go のランタイムです。一つの goroutine が `io_uring` のイベントループを駆動し、操作の完了に応じてハンドラーを呼び出します。ある接続への書き込みが進行中でも、ループは別の接続からの読み取りを処理できます。

## TCP エコーサーバー

組み込みのエコーハンドラーは、受け取ったバイト列を同じ接続に書き戻します。`func serve(ctx context.Context) error` の中で `NewEchoHandler(nil)` を使うと、`ListenAndServe` が自身のランタイムにハンドラーを結び付けます。

```go
echo := urex.NewEchoHandler(nil)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

サンプルを起動し、別の端末から `nc 127.0.0.1 9000` で接続します。`hello` と入力して Enter を押すと、同じ行が返ってきます。サーバーの端末で Ctrl+C を押すと停止します。[インストール](#インストール) · [プログラム全体](examples/echo/README.md#run-the-server)

## バイト列からメッセージへ

TCP では、一行が複数回の読み取りに分かれたり、一回の読み取りに複数の行が含まれたりします。行ごとに数えて送り返すには、サンプルのインポートに `fmt` を追加し、先ほどの `return` 文を次のコードに置き換えます。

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

`ServeMux` は `Handler` を実装しているので、`Apply` を使って行単位に区切る `Middleware` で包めます。`he` と `llo\n` が別々の読み取りで届いても、`ServeMux` には `hello\n` が一度に渡ります。データを受け取るコールバックは登録順に呼ばれます。まずカウンターが増え、次にエコーハンドラーが末尾の改行を含む同じ一行を受け取ります。

`hello`、空行、`bye` の順に、各行の末尾で Enter を押して送信します。三行とも返ってきたらサーバーを停止してください。サーバーの端末に `lines=3` と表示されます。[行数を数えるサーバー](docs/middleware/README.md#count-and-echo-lines) · [大文字に変換して返す例](examples/request-reply/README.md) · [通信に使うバイト形式](docs/middleware/README.md#matching-the-wire-format)

`Framed` は `framer.BinaryStream` 形式でメッセージを送受信します。先頭にペイロード長を付けるので、空のメッセージも 1 バイト（`0x00`）を占めます。独自の形式で送受信する場合は `ByteStream` を選べます。どちらのトランスポートでも、入力が正常に終了して EOF に達した後にサーバーから応答できます。[フレームを交換する](examples/native-framed/README.md) · [EOF の後に応答する](examples/guarded-runtime/README.md) · [バイトストリームとデータグラム](docs/transports.md)

UDP では、ペイロードが空でもデータグラムの境界と送信元アドレスが保たれます。[データグラムの例](examples/README.md#observe-packet-boundaries)

## バッファと再試行

`HandleData` に渡される入力スライスが有効なのは、コールバックから戻るまでです。空でないバイト列を TCP で送るとき、`Runtime.Send` は受け付けたデータをコピーするので、呼び出しから戻れば自分の送信バッファを再利用できます。

| 呼び出し | 戻り値 | 次の操作 |
|---|---|---|
| `Runtime.Send` | `nil` | ランタイムは書き込みをキューに入れるか、カーネルに投入しました。完了は `HandleWritten` で確認できます。 |
| `Runtime.Send` | `iox.ErrWouldBlock` | データは受け付け済みです。接続が開いている限り、`Poll` がカーネルへの投入を再試行します。自分で再送すると二重に書き込むおそれがあります。 |
| `Runtime.Send` | `ErrSendQueueFull` | コピーする前に送信が拒否されました。`MaxPendingSendBytes` に収まるデータなら、同じ接続で `HandleWritten` が呼ばれた後に再試行し、戻り値を確認します。上限を超える場合は分割します。 |
| `ByteStream.Borrow` | `iox.ErrWouldBlock` | 書き込み用のバッファはまだ確保できていません。データを保持し、空きができてからもう一度借りてください。 |

組み込みのエコーハンドラーは `ErrSendQueueFull` を `HandleError` に通知し、そのデータを破棄します。自分のハンドラーで再試行する場合は、`HandleData` から戻る前に、容量を制限したバッファにデータをコピーします。`HandleWritten` が知らせるのはローカルでの書き込み完了です。相手がメッセージを処理したかまで知るには、確認応答を返すようにプロトコルを設計します。

確定済みの `Record` は、`Framed.TrySend` が成功するまで呼び出し側が所有します。成功したら、返された `Receipt` の `Observe` を呼びます。`Done` はローカルの送信結果（`Err`）が確定したことを示します。ペイロードのバイト数（`Written`）は、ブロックが解放される（`Released`）まで増えることがあります。両方のフラグが立ったら `Receipt.Return` を呼びます。

空のフレームにはヘッダーだけがあり、ペイロードの長さはゼロです。送信が失敗して `Written == 0` でも、空のメッセージが相手に届いている場合があります。[送信結果の読み方](docs/native.md#output) · [受信側で観測できること](examples/native-framed/README.md#what-the-receiver-can-see-after-a-failed-send)

<a name="design-principles"></a>

## I/O API の選び方

Proactor モデルでは、先に操作を投入し、後からその完了を処理します。ループをどのコードが駆動し、結果をどう受け取るかに応じて API を選びます。[Proactor パターンの原論文](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)

| API | 用途 |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | TCP 接続、UDP データグラム、タイマーを扱います。`Run` にループを任せることも、自分で `Start` と `Poll` を呼ぶこともできます。受け入れたソケットはランタイムが所有します。コールバックは速やかに戻るようにします。 |
| [`Backend`](agents/surfaces/backend.md) | 単発の操作を投入し、トークンで完了通知と対応付けます。通常の I/O バッファは、対象操作の完了を確認するまで有効に保ちます。`AcceptOp` や `OpenAtOp` が成功したら、受け取ったファイル記述子を引き渡すか、自分で閉じます。 |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | 単発の操作が完了すると、`takt.Loop` が中断中の計算を再開します。完了を待たずに `Loop.Drain` を呼ぶ場合は、`LoopBackend.Submit` が返すネイティブトークンを記録し、対応する操作の完了を受け取るまで各バッファを保持します。 |
| [`StreamBackend`](agents/surfaces/stream.md) | 一度の購読で、受け入れた接続や読み取りの結果を繰り返し受け取ります。最後のイベント（`More == false`）でも `HasValue` を確認します。受信結果の `Value.HasBuffer` が真なら、エラー時もバッファのグループと ID が分かります。受け入れたソケットは一つずつ引き渡すか閉じます。 |

どのリソースを自分のコードで管理し、いつ解放できるかは、[タスク別索引](agents/INDEX.md)から確認できます。[接続ポリシー](docs/policy.md) · [用途別のサンプル](examples/README.md)

## コールバックからプロトコルへ

受信したデータを一度だけ送り返して接続を閉じるには、`code.hybscloud.com/kont` をインポートし、最初の TCP エコーサーバーの `serve` の本体を次のコードに置き換えます。

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`NewEffHandler` は接続を受け入れるたびに `kont.Eff` を開始します。`RecvBind` で最初のデータを受け取り、`SendThen` でローカルの書き込みが完了してから `PerformClose` による切断に進みます。[一回分を送り返して接続を閉じる](examples/effect-protocol/README.md)

次に、センサーの測定値を問い合わせるクライアントが、TCP で 2 バイトのキーを送って書き込み側を閉じる場合を考えます。3 バイト目があれば要求は無効なので、サーバーは入力の EOF を待ってからメモリ上の測定値を検索します。`ByteStream` ではその後も応答を送れます。バッファの空きを待つ場合は、検索結果を保持し、次の送信時に権限を確認し直します。

| 実現したいこと | API の使い方 |
|---|---|
| キーがそろったか判定する · [`tempo`](https://code.hybscloud.com/tempo) | `tempo.Both` でキーと EOF の状態を組にします。`OnData` では `Step` で最大 2 バイトを保持し、余分な入力があれば記録します。`OnEnd` では `urex.Input` の EOF を記録します。`Observe` で両方の状態を読み取れます。 |
| 検索要求と応答のやり取りを記述する · [`sess`](https://code.hybscloud.com/sess) | 要求を扱う側の `sess.ExprSendThen` と検索側の `sess.ExprRecvBind` を組にします。応答では検索側が送り、要求を扱う側が受け取ります。`sess.RunExpr` はローカルな役割ごとの結果を返します。要求を扱う側の結果を、ソケットに書き込むコードに渡します。 |
| 送信領域が空くのを待つ · [`kont`](https://code.hybscloud.com/kont) | 検索済みの値を書き込む操作を `kont.ExprPerform` で表し、`takt.Step` で中断状態を取り出します。`ByteStream.Borrow` が `iox.ErrWouldBlock` を返したら、その中断状態を保持します。次の試行では再検索せずに同じ値を送れます。 |
| 現在の送信権限を確認する · [`cove`](https://code.hybscloud.com/cove) | 試行のたびに `Policy.Local` でエンドポイントの権限を読み直し、`cove.CheckSuspensionExpr` で保留中の書き込みを検査します。エンドポイントがすでに無効な場合や、許可が取り消されている場合は、中断状態を破棄します。 |

`Runtime.Poll` を駆動する goroutine で、ディスパッチャーと確認済みの中断状態を `takt.AdvanceSuspension` に渡します。`ByteStream.TrySend` がレコードを受理した後は、許可が変わってもレシートを保持します。`Done` と `Released` の両方を確認したら `Receipt.Return` で返します。

### 検索サービスを動かす

アプリケーションのモジュール内に `lookup` ディレクトリを作り、送信権限を確認する TCP サンプルの `main.go` と `reply.go` をコピーします。`reply.go` のパッケージスコープに次のテーブルと関数を追加し、`prepareReply` 内の `worker` の定義を `worker := sess.ExprRecvBind(lookup)` に置き換えます。[サーバーのコード](examples/guarded-runtime/main.go) · [プロトコルのコード](examples/guarded-runtime/reply.go)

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

`lookup` ディレクトリで `go run . -listen 127.0.0.1:9000` を実行してサーバーを起動します。別の端末で OpenBSD 版 netcat を使い、キーを送ってクライアントの書き込み側を閉じます。[OpenBSD 版 netcat のマニュアル](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

このコマンドはキー `07 35` を送り、応答の `00 2a` を表示します。先頭の `00` はキーが見つかったことを示し、`2a` は測定値（十進数の 42）です。別のキーを試すときは、そのつどサーバーを起動し直します。二つ目の八進エスケープを `\066` にすると、キー `07 36` に対して `00 00`（測定値はゼロ）が返ります。`\067` なら、キー `07 37` に対して `01 00`（未登録）が返ります。

キーの長さが誤っている場合や、送信を再試行する前に許可が取り消された場合は、クライアントに応答が届かず EOF になります。[再試行と許可の取り消し](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait) · [takt で計算を進める](examples/runner/README.md)

## 応答が届かず再試行するとき

サーバーが書き込みを終えても、クライアントに応答が届かないことがあります。[ルームのプロトコル](examples/match/README.md)で、プレイヤーがプール 0 の席を一つ要求し、[lobby](lobby) が `PoolFull` と判定したとします。応答が届かない間に席が一つ空きました。

プレイヤーは最初の要求ではコード `0x2101` を使い、再試行ではパス `/match/fill` を使います。[dispatch](dispatch/example_test.go) ではこの二つを同じアクションの名前として登録できます。どちらか一つでも十分です。

サーバーは再び権限を確認します。権限が有効でも、同じセッションで同じ要求をシーケンス番号 1 のまま再送すれば、元の判定結果 `PoolFull` が返ります。番号 2 で新たに要求すれば、空いた席を取得できます。[視界の例](examples/testdata/roomview/README.md)では、静止したままの二人が同じルームに入ると、互いの姿が見えるようになります。

[lobby.NewWithPolicy](lobby/example_test.go) を使うと、参加可能なルームのうち人数が最も少ないルームを優先したり、誰かが着席している間だけ招待を必須にしたりできます。

## インストール

```sh
go get code.hybscloud.com/urex
```

Go 1.27 以降と、`io_uring` が有効な Linux 6.18 以降を使用します。対応アーキテクチャは amd64、arm64、riscv64、loong64 です。arm64 のデフォルトビルドには FEAT_LSE2 が必要です。本番用ビルドとベンチマークには、`atomix` の組み込み関数でアトミック操作をインライン化する Go コンパイラを使用します。[コンパイラのリリース](https://github.com/hayabusa-cloud/go/releases)

デフォルト設定のリング一つにつき、64 MiB のメモリをロックできるようにしてください。同じアカウントでフレームを送受信する二つのプロセスを動かす場合は、合わせて 128 MiB 必要です。[ベンチマークの設定と測定](docs/performance.md)

本プロジェクトは [sox](https://code.hybscloud.com/sox) に着想を得ています。

## ライセンス

[MIT ライセンス](LICENSE)。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
