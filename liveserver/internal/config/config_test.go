package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := load(env(nil))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.ListenAddr != ":8080" || c.StreamName != "test" {
		t.Errorf("unexpected defaults: %+v", c)
	}
	if c.VideoWidth != 1280 || c.VideoHeight != 720 || c.VideoFPS != 30 || c.VideoGOP != 30 {
		t.Errorf("video defaults do not match spec: %dx%d %dfps gop=%d", c.VideoWidth, c.VideoHeight, c.VideoFPS, c.VideoGOP)
	}
	if c.SnapshotInterval != time.Second {
		t.Errorf("SnapshotInterval = %v, want 1s", c.SnapshotInterval)
	}
	if c.MediaMTXHLSURL.String() != "http://mediamtx:8888" {
		t.Errorf("MediaMTXHLSURL = %v", c.MediaMTXHLSURL)
	}
	if c.AutoStart {
		t.Error("AutoStart should default to false")
	}
	if c.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v", c.LogLevel)
	}
}

func TestLoadOverrides(t *testing.T) {
	c, err := load(env(map[string]string{
		"LISTEN_ADDR":          ":9000",
		"VIDEO_FPS":            "60",
		"SNAPSHOT_INTERVAL":    "500ms",
		"EXPERIMENT_AUTOSTART": "true",
		"LOG_LEVEL":            "debug",
		"MEDIAMTX_HLS_URL":     "http://localhost:18888",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.ListenAddr != ":9000" || c.VideoFPS != 60 || c.SnapshotInterval != 500*time.Millisecond ||
		!c.AutoStart || c.LogLevel != slog.LevelDebug || c.MediaMTXHLSURL.Host != "localhost:18888" {
		t.Errorf("overrides not applied: %+v", c)
	}
}

func TestLoadInvalid(t *testing.T) {
	cases := map[string]map[string]string{
		"VIDEO_FPS":            {"VIDEO_FPS": "abc"},
		"VIDEO_WIDTH":          {"VIDEO_WIDTH": "0"},
		"SNAPSHOT_INTERVAL":    {"SNAPSHOT_INTERVAL": "-1s"},
		"EXPERIMENT_AUTOSTART": {"EXPERIMENT_AUTOSTART": "maybe"},
		"MEDIAMTX_HLS_URL":     {"MEDIAMTX_HLS_URL": "ftp://x"},
		"STREAM_NAME":          {"STREAM_NAME": "a/b"},
		"RTSP_TRANSPORT":       {"RTSP_TRANSPORT": "http"},
		"LOG_LEVEL":            {"LOG_LEVEL": "verbose"},
		"RESTART_BACKOFF_MIN":  {"RESTART_BACKOFF_MIN": "20s", "RESTART_BACKOFF_MAX": "10s"},
	}
	for key, m := range cases {
		t.Run(key, func(t *testing.T) {
			_, err := load(env(m))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), key) {
				t.Errorf("error %q does not mention %s", err, key)
			}
		})
	}
}
