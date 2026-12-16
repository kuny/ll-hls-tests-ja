// Package server は liveserver の HTTP ハンドラーを提供する。
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kuny/ll-hls-tests-ja/liveserver/internal/experiment"
)

// Experiment は実験状態を操作するためのインターフェース。
type Experiment interface {
	Status() experiment.Status
	Snapshot() (experiment.Snapshot, bool)
	SetEnabled(ctx context.Context, enabled bool) (experiment.Status, error)
}

// Options はサーバーの設定。
type Options struct {
	// HLSUpstream は MediaMTX の HLS サーバーのベース URL。
	HLSUpstream *url.URL
	// StreamName は中継対象のストリーム名（/hls/<StreamName>/ を中継する）。
	StreamName string
	// Static は画面用の静的ファイル（index.html を含む）。
	Static fs.FS
}

// New は liveserver の HTTP ハンドラーを生成する。
func New(exp Experiment, log *slog.Logger, opts Options) http.Handler {
	s := &server{exp: exp, log: log}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", s.handleIndex(opts.Static))
	mux.Handle("GET /static/", http.StripPrefix("/static/", staticHandler(opts.Static)))
	mux.HandleFunc("GET /live.jpg", s.handleSnapshot)
	mux.Handle("GET /hls/"+opts.StreamName+"/", s.hlsProxy(opts.HLSUpstream))
	mux.HandleFunc("GET /api/experiment", s.handleGetExperiment)
	mux.HandleFunc("PUT /api/experiment", s.handlePutExperiment)
	mux.HandleFunc("GET /healthz", s.handleHealthz)

	return s.logRequests(mux)
}

type server struct {
	exp Experiment
	log *slog.Logger
}

func (s *server) handleIndex(static fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(static, "index.html")
		if err != nil {
			s.log.Error("index.html を読み込めません", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
	}
}

func staticHandler(static fs.FS) http.Handler {
	h := http.FileServerFS(static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" || strings.HasSuffix(r.URL.Path, "/") { // ディレクトリ一覧は返さない
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

func (s *server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	snap, ok := s.exp.Snapshot()
	if !ok {
		http.Error(w, "静止画はまだありません", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(snap.Data)))
	w.Header().Set("Last-Modified", snap.At.UTC().Format(http.TimeFormat))
	w.Header().Set("X-Snapshot-Time", snap.At.Format(time.RFC3339Nano))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(snap.Data)
}

func (s *server) handleGetExperiment(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.exp.Status())
}

type putExperimentRequest struct {
	Enabled *bool `json:"enabled"`
}

func (s *server) handlePutExperiment(w http.ResponseWriter, r *http.Request) {
	var req putExperimentRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "リクエストの JSON が不正です: "+err.Error())
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "リクエストの JSON の後に余分なデータがあります")
		return
	}
	if req.Enabled == nil {
		writeError(w, http.StatusBadRequest, `"enabled"（true / false）を指定してください`)
		return
	}

	// クライアントが切断しても停止処理は最後まで行う。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	st, err := s.exp.SetEnabled(ctx, *req.Enabled)
	if err != nil {
		s.log.Error("実験状態を変更できませんでした", "enabled", *req.Enabled, "error", err)
		writeError(w, http.StatusInternalServerError, "実験状態を変更できませんでした: "+err.Error())
		return
	}
	s.log.Info("実験状態を変更しました", "enabled", st.Enabled, "remote", r.RemoteAddr)
	writeJSON(w, http.StatusOK, st)
}

func (s *server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// hlsProxy は /hls/<stream>/<file> を MediaMTX の <upstream>/<stream>/<file> へ中継する。
// LL-HLS のブロッキングリクエスト（_HLS_msn, _HLS_part）のクエリはそのまま渡す。
func (s *server) hlsProxy(upstream *url.URL) http.Handler {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   100,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, // ブロッキングプレイリストの待ち時間を考慮
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			pr.Out.URL.Path = strings.TrimSuffix(upstream.Path, "/") + strings.TrimPrefix(pr.In.URL.Path, "/hls")
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.SetXForwarded()
		},
		// MediaMTX はクッキー確認のため /<stream>/index.m3u8?cookieCheck=1 のような
		// 絶対パスへリダイレクトするので、/hls 配下のパスに書き換える。
		ModifyResponse: func(resp *http.Response) error {
			loc := resp.Header.Get("Location")
			if strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
				resp.Header.Set("Location", "/hls"+strings.TrimPrefix(loc, strings.TrimSuffix(upstream.Path, "/")))
			}
			return nil
		},
		Transport:     transport,
		FlushInterval: -1, // パートを受け取り次第ブラウザへ流す
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return // クライアント切断
			}
			s.log.Warn("MediaMTX への中継に失敗しました", "path", r.URL.Path, "error", err)
			http.Error(w, "MediaMTX に接続できません", http.StatusBadGateway)
		},
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// Unwrap は http.ResponseController（Flush 等）のために元の ResponseWriter を返す。
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush は ReverseProxy の即時フラッシュに対応する。
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// logRequests はアクセスログを出力する。HLS と静止画は頻度が高いため debug レベルで出力する。
func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		level := slog.LevelInfo
		switch {
		case rec.status >= 500:
			level = slog.LevelWarn
		case strings.HasPrefix(r.URL.Path, "/hls/") || r.URL.Path == "/live.jpg" ||
			r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/static/") ||
			(r.URL.Path == "/api/experiment" && r.Method == http.MethodGet):
			level = slog.LevelDebug
		}
		s.log.Log(r.Context(), level, "http",
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"status", rec.status,
			"bytes", rec.bytes,
			"duration", fmt.Sprintf("%.1fms", float64(time.Since(start).Microseconds())/1000),
		)
	})
}
