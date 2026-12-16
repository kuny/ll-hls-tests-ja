// liveserver は LL-HLS 配信実験用の Web サーバー。
// FFmpeg の起動・停止、静止画の配信、MediaMTX への HLS リクエストの中継を行う。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kuny/ll-hls-tests-ja/liveserver/internal/config"
	"github.com/kuny/ll-hls-tests-ja/liveserver/internal/experiment"
	"github.com/kuny/ll-hls-tests-ja/liveserver/internal/server"
	"github.com/kuny/ll-hls-tests-ja/liveserver/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("liveserver を終了します", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)

	workDir, err := os.MkdirTemp("", "liveserver-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	ff, err := experiment.NewFFmpeg(cfg, workDir)
	if err != nil {
		return err
	}
	mgr := experiment.NewManager(ff, log, experiment.Options{
		SnapshotInterval:  cfg.SnapshotInterval,
		RestartBackoffMin: cfg.RestartBackoffMin,
		RestartBackoffMax: cfg.RestartBackoffMax,
		StopTimeout:       cfg.StopTimeout,
	})

	handler := server.New(mgr, log, server.Options{
		HLSUpstream: cfg.MediaMTXHLSURL,
		StreamName:  cfg.StreamName,
		Static:      web.Static(),
	})
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.AutoStart {
		if _, err := mgr.SetEnabled(ctx, true); err != nil {
			return err
		}
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("liveserver を起動しました",
			"addr", cfg.ListenAddr,
			"mediamtx", cfg.MediaMTXHLSURL.String(),
			"rtsp", cfg.RTSPURL,
			"video", map[string]any{"width": cfg.VideoWidth, "height": cfg.VideoHeight, "fps": cfg.VideoFPS, "gop": cfg.VideoGOP},
			"snapshotInterval", cfg.SnapshotInterval,
		)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		_, _ = mgr.SetEnabled(context.Background(), false)
		return err
	case <-ctx.Done():
	}

	log.Info("終了処理を開始します")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.StopTimeout+5*time.Second)
	defer cancel()
	if _, err := mgr.SetEnabled(shutdownCtx, false); err != nil {
		log.Error("実験の停止に失敗しました", "error", err)
	}
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("HTTP サーバーの停止に失敗しました", "error", err)
	}
	log.Info("liveserver を終了しました")
	return nil
}
