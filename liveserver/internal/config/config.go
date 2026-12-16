// Package config は環境変数から liveserver の設定値を読み込む。
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config は liveserver の全設定値を保持する。
type Config struct {
	// ListenAddr は HTTP サーバーの待ち受けアドレス。
	ListenAddr string
	// MediaMTXHLSURL は MediaMTX の HLS サーバーのベース URL。
	MediaMTXHLSURL *url.URL
	// StreamName は MediaMTX 上のパス名（/hls/<StreamName>/ として公開する）。
	StreamName string
	// RTSPURL はテスト映像の配信先・静止画切り出し元の RTSP URL。
	RTSPURL string
	// RTSPTransport は RTSP のトランスポート（tcp / udp）。
	RTSPTransport string

	// FFmpegPath は FFmpeg 実行ファイルのパス。
	FFmpegPath string
	// FontFile は drawtext で使用するフォントファイル（空ならデフォルト）。
	FontFile string

	VideoWidth   int
	VideoHeight  int
	VideoFPS     int
	VideoGOP     int
	VideoBitrate string
	X264Preset   string

	// SnapshotInterval は静止画の更新間隔。
	SnapshotInterval time.Duration
	// SnapshotQuality は JPEG 品質（FFmpeg の -q:v、2〜31、小さいほど高画質）。
	SnapshotQuality int

	// RestartBackoffMin / RestartBackoffMax は FFmpeg 異常終了時の再起動待ち時間の範囲。
	RestartBackoffMin time.Duration
	RestartBackoffMax time.Duration
	// StopTimeout は FFmpeg 停止時に SIGINT 後 SIGKILL するまでの猶予。
	StopTimeout time.Duration

	// AutoStart が true の場合、起動時に実験を開始する。
	AutoStart bool
	// LogLevel はログレベル。
	LogLevel slog.Level
}

// Load は環境変数から設定を読み込む。不正な値があればエラーを返す。
func Load() (*Config, error) {
	return load(os.Getenv)
}

func load(getenv func(string) string) (*Config, error) {
	p := parser{getenv: getenv}
	c := &Config{
		ListenAddr:        p.str("LISTEN_ADDR", ":8080"),
		StreamName:        p.str("STREAM_NAME", "test"),
		RTSPURL:           p.str("RTSP_URL", "rtsp://mediamtx:8554/test"),
		RTSPTransport:     p.str("RTSP_TRANSPORT", "tcp"),
		FFmpegPath:        p.str("FFMPEG_PATH", "ffmpeg"),
		FontFile:          p.str("FONT_FILE", ""),
		VideoWidth:        p.intRange("VIDEO_WIDTH", 1280, 16, 7680),
		VideoHeight:       p.intRange("VIDEO_HEIGHT", 720, 16, 4320),
		VideoFPS:          p.intRange("VIDEO_FPS", 30, 1, 120),
		VideoGOP:          p.intRange("VIDEO_GOP", 30, 1, 600),
		VideoBitrate:      p.str("VIDEO_BITRATE", "2500k"),
		X264Preset:        p.str("X264_PRESET", "veryfast"),
		SnapshotInterval:  p.duration("SNAPSHOT_INTERVAL", time.Second),
		SnapshotQuality:   p.intRange("SNAPSHOT_QUALITY", 5, 2, 31),
		RestartBackoffMin: p.duration("RESTART_BACKOFF_MIN", time.Second),
		RestartBackoffMax: p.duration("RESTART_BACKOFF_MAX", 10*time.Second),
		StopTimeout:       p.duration("STOP_TIMEOUT", 5*time.Second),
		AutoStart:         p.boolean("EXPERIMENT_AUTOSTART", false),
		LogLevel:          p.level("LOG_LEVEL", slog.LevelInfo),
	}
	c.MediaMTXHLSURL = p.url("MEDIAMTX_HLS_URL", "http://mediamtx:8888")

	if c.StreamName == "" || strings.ContainsAny(c.StreamName, "/?#") {
		p.fail("STREAM_NAME", c.StreamName, "スラッシュ等を含まない空でない名前を指定してください")
	}
	if c.RTSPTransport != "tcp" && c.RTSPTransport != "udp" {
		p.fail("RTSP_TRANSPORT", c.RTSPTransport, "tcp または udp を指定してください")
	}
	if c.RestartBackoffMin > c.RestartBackoffMax {
		p.fail("RESTART_BACKOFF_MIN", c.RestartBackoffMin.String(), "RESTART_BACKOFF_MAX 以下にしてください")
	}
	if p.err != nil {
		return nil, p.err
	}
	return c, nil
}

type parser struct {
	getenv func(string) string
	err    error
}

func (p *parser) fail(key, value, reason string) {
	if p.err == nil {
		p.err = fmt.Errorf("環境変数 %s=%q が不正です: %s", key, value, reason)
	}
}

func (p *parser) str(key, def string) string {
	if v := strings.TrimSpace(p.getenv(key)); v != "" {
		return v
	}
	return def
}

func (p *parser) intRange(key string, def, min, max int) int {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		p.fail(key, v, fmt.Sprintf("%d〜%d の整数を指定してください", min, max))
		return def
	}
	return n
}

func (p *parser) duration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		p.fail(key, v, "正の時間（例: 1s, 500ms）を指定してください")
		return def
	}
	return d
}

func (p *parser) boolean(key string, def bool) bool {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		p.fail(key, v, "true または false を指定してください")
		return def
	}
	return b
}

func (p *parser) level(key string, def slog.Level) slog.Level {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	var l slog.Level
	if err := l.UnmarshalText([]byte(v)); err != nil {
		p.fail(key, v, "debug / info / warn / error のいずれかを指定してください")
		return def
	}
	return l
}

func (p *parser) url(key, def string) *url.URL {
	v := p.str(key, def)
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		p.fail(key, v, "http(s)://host:port 形式の URL を指定してください")
		u, _ = url.Parse(def)
	}
	return u
}
