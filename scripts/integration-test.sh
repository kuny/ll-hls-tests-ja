#!/bin/sh
# Docker Compose でシステムを起動し、API・静止画・LL-HLS 配信をエンドツーエンドで確認する。
#   使い方: ./scripts/integration-test.sh [--keep]
#   --keep を付けると終了後もコンテナを停止しない。
set -eu

cd "$(dirname "$0")/.."
BASE="${BASE_URL:-http://127.0.0.1:8080}"
KEEP=0
[ "${1:-}" = "--keep" ] && KEEP=1

TMP="$(mktemp -d)"
COOKIES="$TMP/cookies"
cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    echo "---- liveserver logs ----"
    docker compose logs --tail 40 liveserver || true
  fi
  if [ $KEEP -eq 0 ]; then
    docker compose down --remove-orphans >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP"
  exit $status
}
trap cleanup EXIT

pass() { echo "  ok   $1"; }
fail() { echo "  FAIL $1" >&2; exit 1; }

# wait_until <秒> <説明> <コマンド...>
wait_until() {
  timeout=$1 desc=$2
  shift 2
  i=0
  while ! "$@" >/dev/null 2>&1; do
    i=$((i + 1))
    [ $i -ge "$timeout" ] && fail "$desc（${timeout}秒待っても満たされません）"
    sleep 1
  done
  pass "$desc"
}

state_is() { curl -fsS "$BASE/api/experiment" | grep -q "\"state\":\"$1\""; }
put() { curl -sS -o "$TMP/body" -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d "$1" "$BASE/api/experiment"; }
snapshot_time() { curl -fsS -D - -o "$TMP/live.jpg" "$BASE/live.jpg" | tr -d '\r' | awk -F': ' 'tolower($1)=="x-snapshot-time"{print $2}'; }
hls() { curl -fsSL -b "$COOKIES" -c "$COOKIES" "$BASE/hls/test/$1"; }

echo "== 起動"
docker compose up -d --build
wait_until 60 "GET /healthz が 200" curl -fsS "$BASE/healthz"

echo "== 画面"
curl -fsS "$BASE/" | grep -q 'experiment-toggle' && pass "GET / にトグルがある" || fail "GET /"
curl -fsS -o /dev/null "$BASE/static/vendor/video.min.js" && pass "Video.js が配信されている" || fail "Video.js"

echo "== API"
put '{"enabled": false}' >/dev/null
state_is stopped && pass "初期状態は stopped" || fail "初期状態"
[ "$(put '{"enabled": "yes"}')" = 400 ] && pass "不正なリクエストは 400" || fail "不正なリクエスト"
[ "$(put '{}')" = 400 ] && pass "enabled なしは 400" || fail "enabled なし"
[ "$(put '{"enabled": true}')" = 200 ] && pass "PUT enabled=true が 200" || fail "PUT true"
wait_until 30 "状態が running になる" state_is running

echo "== 静止画"
t1="$(snapshot_time)"
[ "$(head -c 2 "$TMP/live.jpg" | od -An -tx1 | tr -d ' ')" = "ffd8" ] && pass "GET /live.jpg が JPEG" || fail "JPEG ではありません"
sleep 2.5
t2="$(snapshot_time)"
[ -n "$t1" ] && [ "$t1" != "$t2" ] && pass "静止画が更新される ($t1 -> $t2)" || fail "静止画が更新されません"

echo "== LL-HLS"
hls index.m3u8 > "$TMP/master.m3u8" && grep -q '#EXT-X-STREAM-INF' "$TMP/master.m3u8" && pass "マスタープレイリスト" || fail "マスタープレイリスト"
media="$(grep -v '^#' "$TMP/master.m3u8" | grep m3u8 | head -1)"
hls "$media" > "$TMP/media.m3u8"
grep -q '#EXT-X-PART-INF:PART-TARGET=0.2' "$TMP/media.m3u8" && pass "パート長 200ms" || fail "PART-TARGET"
grep -q '#EXT-X-TARGETDURATION:1$' "$TMP/media.m3u8" && pass "セグメント長 1 秒" || fail "TARGETDURATION"
grep -q 'CAN-BLOCK-RELOAD=YES' "$TMP/media.m3u8" && pass "ブロッキングリロード対応" || fail "CAN-BLOCK-RELOAD"
grep -q 'RESOLUTION=1280x720' "$TMP/master.m3u8" && grep -q 'FRAME-RATE=30' "$TMP/master.m3u8" && pass "1280x720 / 30fps" || fail "解像度・フレームレート"
part="$(grep -o 'URI="[^"]*part[0-9]*\.mp4"' "$TMP/media.m3u8" | tail -1 | sed 's/URI="//; s/"$//')"
[ -n "$part" ] && hls "$part" > "$TMP/part.mp4" && [ -s "$TMP/part.mp4" ] && pass "パート取得 ($part, $(wc -c < "$TMP/part.mp4" | tr -d ' ') bytes)" || fail "パート取得"
# 次のパートをブロッキングリクエストで要求する
msn="$(awk -F: '/#EXT-X-MEDIA-SEQUENCE/{print $2}' "$TMP/media.m3u8")"
segs="$(grep -c '^#EXTINF' "$TMP/media.m3u8")"
next=$((msn + segs))
case "$media" in *\?*) sep='&' ;; *) sep='?' ;; esac
hls "${media}${sep}_HLS_msn=${next}&_HLS_part=0" | grep -q "#EXT-X-PART" && pass "ブロッキングリクエスト (_HLS_msn=$next)" || fail "ブロッキングリクエスト"

echo "== 障害時の挙動（MediaMTX 再起動）"
docker compose restart mediamtx >/dev/null 2>&1
before="$(snapshot_time)"
sleep 6 # 再起動前の静止画が古くなるまで待つ（5 秒以上更新がなければ error 扱い）
wait_until 30 "状態が running に復帰する" state_is running
[ "$(snapshot_time)" != "$before" ] && pass "静止画の更新が再開する" || fail "静止画の更新が再開しません"

echo "== 停止"
[ "$(put '{"enabled": false}')" = 200 ] && pass "PUT enabled=false が 200" || fail "PUT false"
state_is stopped && pass "状態が stopped" || fail "停止状態"
t3="$(snapshot_time)"
sleep 2.5
t4="$(snapshot_time)"
[ "$t3" = "$t4" ] && pass "停止後は静止画が更新されない" || fail "停止後も静止画が更新されています"
docker compose top liveserver | grep -q '[f]fmpeg' && fail "FFmpeg が残っています" || pass "FFmpeg が終了している"

echo "すべての結合テストに成功しました"
