#!/bin/sh
# Video.js を liveserver/web/static/vendor へ取得する。
# Docker ビルドでは Dockerfile 内で同じ処理を行うため、ローカルで go run する場合のみ必要。
set -eu

VIDEOJS_VERSION="${VIDEOJS_VERSION:-8.24.1}"
DEST="${1:-$(dirname "$0")/../liveserver/web/static/vendor}"
BASE="https://cdn.jsdelivr.net/npm/video.js@${VIDEOJS_VERSION}/dist"

mkdir -p "$DEST"
for f in video.min.js video-js.min.css; do
  echo "downloading ${BASE}/${f}"
  curl -fsSL --retry 3 -o "${DEST}/${f}" "${BASE}/${f}"
done
echo "Video.js ${VIDEOJS_VERSION} を ${DEST} に配置しました"
