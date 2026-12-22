# LL-HLS 配信実験システム

FFmpeg で生成した時刻入りテスト映像を MediaMTX へ RTSP で配信し、LL-HLS（Low-Latency HLS）でブラウザから視聴するための実験用システムです。
配信中の映像から 1 秒ごとに静止画（JPEG）を切り出して表示する機能もあります。

仕様は [CLAUDE.md](CLAUDE.md) を参照してください。

## 比較実験について

このリポジトリは、日本的な普通の仕様書（概要・構成・画面・機能・API・非機能要件）だけで Claude Code が作った版です。
同じ LL-HLS テスト環境を、合格ライン（判定条件）を中心に据えた指示で ChatGPT と Claude Code が作った版が [ll-hls-tests](https://github.com/kuny/ll-hls-tests) です。
仕様の形でエージェントの探査と判定がどう変わるかを比べるための対になっています。

## 構成

```
ブラウザ ── HTTP :8080 ──> liveserver (Go) ──── HTTP :8888 (LL-HLS) ───> mediamtx
                              │  ▲                                          ▲  │
                              │  └── FFmpeg（静止画切り出し）<── RTSP ───────┘  │
                              └───── FFmpeg（テスト映像生成）─── RTSP :8554 ────┘
```

| コンテナ | 役割 |
|---|---|
| liveserver | Web サーバー、FFmpeg の起動・停止、静止画の配信、HLS リクエストの MediaMTX への中継 |
| mediamtx | RTSP 受信、LL-HLS 配信（[MediaMTX](https://github.com/bluenviron/mediamtx) 1.22.1） |

- テスト映像: 1280×720 / 30fps / H.264 / GOP 30 フレーム（B フレームなし、`-tune zerolatency`）。
  画面中央に `YYYY-MM-DD HH:MM:SS.mmm` 形式の時刻（ミリ秒まで）とフレーム番号を焼き込みます。
- LL-HLS: セグメント長 1 秒、パート長 200 ミリ秒（fMP4）。
- 静止画: 配信中の RTSP を FFmpeg で受信し、1 秒ごとに JPEG に変換して liveserver のメモリに保持します。
- 動画再生: [Video.js](https://videojs.com/) 8.24.1（VHS の LL-HLS 対応を有効化）。Video.js は Docker ビルド時に取得します。

## 必要なもの

- Docker と Docker Compose（v2 以降）

## 使い方

```bash
docker compose up -d --build
```

ブラウザで <http://127.0.0.1:8080/> を開きます。

1. 右上の **実験** トグルを ON にすると FFmpeg が起動し、数秒で状態が「実行中」になり静止画が 1 秒ごとに更新されます。
2. **再生** ボタンで動画プレイヤーが表示され、LL-HLS の再生が始まります（自動再生のためミュートで開始します）。
3. **静止画に戻る** ボタンでプレイヤーを閉じ、静止画表示に戻ります。
4. トグルを OFF にすると FFmpeg を停止し、静止画の更新も止まります（最後の静止画は表示されたままです）。
5. FFmpeg の異常終了や MediaMTX への接続失敗などが起きた場合は、状態表示にエラー内容を表示します。FFmpeg は自動で再起動され、復旧すると表示も「実行中」に戻ります。

### 遅延の確認方法

画面右上の「ブラウザ時刻」と、映像に焼き込まれた時刻を比べると、おおよその配信遅延が分かります。
（コンテナとブラウザが同じマシンで動いていれば時計は一致しています。）
手元の環境（同一マシン、Chrome 系ブラウザ）では、再生位置がライブエッジから 0.1〜0.5 秒程度遅れる程度で再生できました。

停止するには:

```bash
docker compose down
```

ログは各コンテナの標準出力に出力されます。

```bash
docker compose logs -f liveserver
```

## API

| メソッド | パス | 説明 |
|---|---|---|
| GET | `/` | メイン画面 |
| GET | `/live.jpg` | 最新の静止画（未取得の場合は 404）。`X-Snapshot-Time` ヘッダーに取得時刻 |
| GET | `/hls/test/<ファイル名>` | LL-HLS プレイリスト・セグメント（MediaMTX へ中継） |
| GET | `/api/experiment` | 実験状態の取得 |
| PUT | `/api/experiment` | 実験状態の変更 |
| GET | `/healthz` | ヘルスチェック（`{"status":"ok"}`） |

### 実験状態の変更

```bash
curl -X PUT -H 'Content-Type: application/json' -d '{"enabled": true}' http://127.0.0.1:8080/api/experiment
```

リクエストは `{"enabled": true}` または `{"enabled": false}` です。`enabled` がない、型が違う、不明なフィールドがあるなどの場合は `400` と `{"error": "..."}` を返します。

### 実験状態のレスポンス

```json
{
  "enabled": true,
  "state": "running",
  "startedAt": "2026-12-16T16:22:35.661+09:00",
  "lastSnapshotAt": "2026-12-16T16:22:40.984+09:00"
}
```

| `state` | 意味 |
|---|---|
| `stopped` | 停止中 |
| `starting` | 開始処理中（最初の静止画を取得するまで） |
| `running` | 実行中（静止画が更新されている） |
| `error` | エラー。`error` フィールドに内容を格納（FFmpeg の異常終了、静止画が 5 秒以上更新されない等） |

## 設定（環境変数）

liveserver の設定は環境変数で変更できます。`compose.yaml` は同名の環境変数（または `.env` ファイル）の値を引き継ぎます。

| 環境変数 | デフォルト | 説明 |
|---|---|---|
| `LISTEN_ADDR` | `:8080` | HTTP の待ち受けアドレス |
| `MEDIAMTX_HLS_URL` | `http://mediamtx:8888` | MediaMTX の HLS サーバー |
| `STREAM_NAME` | `test` | 中継するストリーム名（`/hls/<STREAM_NAME>/`） |
| `RTSP_URL` | `rtsp://mediamtx:8554/test` | テスト映像の配信先・静止画の切り出し元 |
| `RTSP_TRANSPORT` | `tcp` | RTSP のトランスポート（`tcp` / `udp`） |
| `FFMPEG_PATH` | `ffmpeg` | FFmpeg のパス |
| `FONT_FILE` | （イメージ内の DejaVu Sans Mono Bold） | 時刻表示に使うフォント |
| `VIDEO_WIDTH` / `VIDEO_HEIGHT` | `1280` / `720` | 解像度 |
| `VIDEO_FPS` | `30` | フレームレート |
| `VIDEO_GOP` | `30` | GOP（キーフレーム間隔、フレーム数） |
| `VIDEO_BITRATE` | `2500k` | 映像ビットレート |
| `X264_PRESET` | `veryfast` | x264 のプリセット |
| `SNAPSHOT_INTERVAL` | `1s` | 静止画の更新間隔 |
| `SNAPSHOT_QUALITY` | `5` | JPEG 品質（2〜31、小さいほど高画質） |
| `RESTART_BACKOFF_MIN` / `RESTART_BACKOFF_MAX` | `1s` / `10s` | FFmpeg 異常終了時の再起動待ち時間（指数バックオフ） |
| `STOP_TIMEOUT` | `5s` | FFmpeg 停止時、SIGINT 後に強制終了するまでの猶予 |
| `EXPERIMENT_AUTOSTART` | `false` | 起動時に実験を開始する |
| `LOG_LEVEL` | `info` | ログレベル（`debug` にすると HLS・静止画のアクセスログも出力） |
| `TZ` | `Asia/Tokyo` | 映像に焼き込む時刻のタイムゾーン（compose.yaml で設定） |

`compose.yaml` 独自の変数:

| 環境変数 | デフォルト | 説明 |
|---|---|---|
| `LIVESERVER_BIND` | `127.0.0.1` | ホスト側の公開アドレス |
| `LIVESERVER_PORT` | `8080` | ホスト側の公開ポート |
| `HLS_SEGMENT_DURATION` | `1s` | MediaMTX のセグメント長（`MTX_HLSSEGMENTDURATION`） |
| `HLS_PART_DURATION` | `200ms` | MediaMTX のパート長（`MTX_HLSPARTDURATION`） |

MediaMTX のその他の設定は [mediamtx/mediamtx.yml](mediamtx/mediamtx.yml) を編集するか、`MTX_<キー名の大文字>` の環境変数で上書きします。
なお、セグメント長は GOP（`VIDEO_GOP / VIDEO_FPS` 秒）に揃えてください。MediaMTX はキーフレームの位置でしかセグメントを区切れません。

## テスト

### 単体テスト

Go 1.24 以降が必要です（FFmpeg や Docker は不要です）。

```bash
cd liveserver && go test -race ./...
```

設定の読み込み、JPEG ストリームの分割、FFmpeg プロセスの起動・停止・異常終了時の再起動とエラー表示、API・静止画・HLS 中継の各ハンドラーをテストします。

### 結合テスト

Docker Compose でシステム全体を起動し、API、静止画の更新、LL-HLS プレイリスト（セグメント長・パート長・ブロッキングリクエスト）、MediaMTX 再起動からの復旧、停止後に FFmpeg が残っていないことを確認します。

```bash
./scripts/integration-test.sh
```

終了後にコンテナを残す場合は `--keep` を付けます。

## ローカルでの開発

Docker を使わずに liveserver を動かす場合は、FFmpeg（drawtext フィルタ対応のもの）と MediaMTX を別途用意してください。

```bash
./scripts/fetch-vendor.sh   # Video.js を liveserver/web/static/vendor に取得
cd liveserver
MEDIAMTX_HLS_URL=http://127.0.0.1:8888 RTSP_URL=rtsp://127.0.0.1:8554/test go run .
```

## ディレクトリ構成

```
.
├── compose.yaml
├── mediamtx/mediamtx.yml        MediaMTX の設定
├── liveserver/
│   ├── Dockerfile
│   ├── main.go                  起動・終了処理
│   ├── internal/config          環境変数の読み込み
│   ├── internal/experiment      FFmpeg の起動・停止・監視、静止画の切り出し
│   ├── internal/server          HTTP ハンドラー（API、静止画、HLS 中継）
│   └── web/static               画面（HTML / CSS / JavaScript）
└── scripts/
    ├── fetch-vendor.sh          Video.js の取得
    └── integration-test.sh      結合テスト
```

## 実装上の注意点

- **低遅延化**: x264 は `zerolatency`・B フレームなし・GOP 固定（シーンチェンジでのキーフレーム挿入なし）、MediaMTX は `hlsAlwaysRemux` で視聴者がいなくても常にセグメントを生成、liveserver の中継はバッファリングせず即時に転送します。
- **MediaMTX のリダイレクト**: MediaMTX は初回アクセス時に `/test/index.m3u8?cookieCheck=1` へリダイレクトするため、liveserver は `Location` ヘッダーを `/hls/test/...` に書き換えて中継します。
- **FFmpeg の停止**: SIGINT で正常終了させ、`STOP_TIMEOUT` 内に終了しなければ強制終了します。liveserver が SIGTERM を受けた場合も FFmpeg を停止してから終了します。
- **開始直後のエラー**: 実験開始直後は、テスト映像が MediaMTX に届く前に静止画切り出し側が接続して失敗することがあります。これは正常な動作のため、最初の静止画を取得するまで（最大 15 秒）はエラー表示せず再試行します。
- **Video.js**: Safari ではネイティブの HLS 再生を、それ以外のブラウザでは Video.js の VHS（LL-HLS 有効）を使用します。
