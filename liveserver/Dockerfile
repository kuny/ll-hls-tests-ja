# syntax=docker/dockerfile:1
# ビルドコンテキストはリポジトリのルート（compose.yaml 参照）

FROM golang:1.27-alpine3.25 AS build
RUN apk add --no-cache curl
WORKDIR /src
COPY liveserver/go.mod ./
RUN go mod download
COPY liveserver/ ./
COPY scripts/fetch-vendor.sh /usr/local/bin/fetch-vendor.sh
ARG VIDEOJS_VERSION=8.24.1
RUN VIDEOJS_VERSION=${VIDEOJS_VERSION} fetch-vendor.sh /src/web/static/vendor
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/liveserver .

FROM alpine:3.25
RUN apk add --no-cache ffmpeg font-dejavu tzdata \
 && adduser -D -H -u 10001 liveserver
COPY --from=build /out/liveserver /usr/local/bin/liveserver
ENV FONT_FILE=/usr/share/fonts/dejavu/DejaVuSansMono-Bold.ttf
USER liveserver
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/liveserver"]
