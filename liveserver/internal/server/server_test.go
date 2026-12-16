package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kuny/ll-hls-tests-ja/liveserver/internal/experiment"
)

type fakeExperiment struct {
	mu       sync.Mutex
	enabled  bool
	snapshot *experiment.Snapshot
	err      error
	calls    []bool
}

func (f *fakeExperiment) Status() experiment.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := experiment.Status{Enabled: f.enabled, State: experiment.StateStopped}
	if f.enabled {
		st.State = experiment.StateRunning
	}
	return st
}

func (f *fakeExperiment) Snapshot() (experiment.Snapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.snapshot == nil {
		return experiment.Snapshot{}, false
	}
	return *f.snapshot, true
}

func (f *fakeExperiment) SetEnabled(ctx context.Context, enabled bool) (experiment.Status, error) {
	f.mu.Lock()
	f.calls = append(f.calls, enabled)
	if f.err != nil {
		f.mu.Unlock()
		return experiment.Status{}, f.err
	}
	f.enabled = enabled
	f.mu.Unlock()
	return f.Status(), nil
}

func newTestServer(t *testing.T, exp Experiment, upstream string) *httptest.Server {
	t.Helper()
	if upstream == "" {
		upstream = "http://127.0.0.1:1"
	}
	u, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	static := fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>LL-HLS</title>")},
		"app.js":     {Data: []byte("console.log(1)")},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(New(exp, log, Options{HLSUpstream: u, StreamName: "test", Static: static}))
	t.Cleanup(srv.Close)
	return srv
}

func do(t *testing.T, method, url, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestIndexAndStatic(t *testing.T) {
	srv := newTestServer(t, &fakeExperiment{}, "")
	resp, body := do(t, "GET", srv.URL+"/", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "LL-HLS") ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %q", resp.StatusCode, body)
	}
	if resp, _ := do(t, "GET", srv.URL+"/static/app.js", ""); resp.StatusCode != 200 {
		t.Fatalf("GET /static/app.js = %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", srv.URL+"/static/", ""); resp.StatusCode != 404 {
		t.Fatalf("GET /static/ = %d, want 404", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", srv.URL+"/nope", ""); resp.StatusCode != 404 {
		t.Fatalf("GET /nope = %d, want 404", resp.StatusCode)
	}
}

func TestHealthz(t *testing.T) {
	srv := newTestServer(t, &fakeExperiment{}, "")
	resp, body := do(t, "GET", srv.URL+"/healthz", "")
	if resp.StatusCode != 200 || !strings.Contains(body, `"ok"`) {
		t.Fatalf("GET /healthz = %d %q", resp.StatusCode, body)
	}
}

func TestExperimentAPI(t *testing.T) {
	exp := &fakeExperiment{}
	srv := newTestServer(t, exp, "")

	resp, body := do(t, "GET", srv.URL+"/api/experiment", "")
	var st experiment.Status
	if err := json.Unmarshal([]byte(body), &st); err != nil || resp.StatusCode != 200 || st.Enabled {
		t.Fatalf("GET = %d %q", resp.StatusCode, body)
	}

	resp, body = do(t, "PUT", srv.URL+"/api/experiment", `{"enabled": true}`)
	if err := json.Unmarshal([]byte(body), &st); err != nil || resp.StatusCode != 200 || !st.Enabled || st.State != experiment.StateRunning {
		t.Fatalf("PUT true = %d %q", resp.StatusCode, body)
	}

	resp, body = do(t, "PUT", srv.URL+"/api/experiment", `{"enabled": false}`)
	if err := json.Unmarshal([]byte(body), &st); err != nil || resp.StatusCode != 200 || st.Enabled {
		t.Fatalf("PUT false = %d %q", resp.StatusCode, body)
	}
	if len(exp.calls) != 2 || exp.calls[0] != true || exp.calls[1] != false {
		t.Fatalf("calls = %v", exp.calls)
	}

	if resp, _ := do(t, "POST", srv.URL+"/api/experiment", `{"enabled": true}`); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d, want 405", resp.StatusCode)
	}
}

func TestExperimentAPIBadRequests(t *testing.T) {
	exp := &fakeExperiment{}
	srv := newTestServer(t, exp, "")
	for _, body := range []string{
		``,
		`not json`,
		`{}`,
		`{"enabled": "yes"}`,
		`{"enabled": true, "extra": 1}`,
		`{"enabled": true} {"enabled": false}`,
		`{"enabled": true, "pad": "` + strings.Repeat("x", 2000) + `"}`,
	} {
		resp, respBody := do(t, "PUT", srv.URL+"/api/experiment", body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(respBody, `"error"`) {
			t.Errorf("PUT %.40q = %d %q, want 400", body, resp.StatusCode, respBody)
		}
	}
	if len(exp.calls) != 0 {
		t.Fatalf("SetEnabled called on bad requests: %v", exp.calls)
	}
}

func TestExperimentAPIError(t *testing.T) {
	srv := newTestServer(t, &fakeExperiment{err: errors.New("boom")}, "")
	resp, body := do(t, "PUT", srv.URL+"/api/experiment", `{"enabled": false}`)
	if resp.StatusCode != 500 || !strings.Contains(body, "boom") {
		t.Fatalf("PUT = %d %q", resp.StatusCode, body)
	}
}

func TestSnapshot(t *testing.T) {
	exp := &fakeExperiment{}
	srv := newTestServer(t, exp, "")
	if resp, _ := do(t, "GET", srv.URL+"/live.jpg", ""); resp.StatusCode != 404 {
		t.Fatalf("GET /live.jpg without snapshot = %d, want 404", resp.StatusCode)
	}
	exp.snapshot = &experiment.Snapshot{Data: []byte{0xFF, 0xD8, 0xFF, 0xD9}, At: time.Now()}
	resp, body := do(t, "GET", srv.URL+"/live.jpg", "")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" ||
		resp.Header.Get("Cache-Control") != "no-store" || body != "\xff\xd8\xff\xd9" {
		t.Fatalf("GET /live.jpg = %d %v %q", resp.StatusCode, resp.Header, body)
	}
}

func TestHLSProxy(t *testing.T) {
	var gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/test/index.m3u8" && r.URL.Query().Get("cookieCheck") == "" {
			http.Redirect(w, r, "/test/index.m3u8?cookieCheck=1", http.StatusFound)
			return
		}
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, "#EXTM3U\n")
	}))
	defer upstream.Close()
	srv := newTestServer(t, &fakeExperiment{}, upstream.URL)

	resp, body := do(t, "GET", srv.URL+"/hls/test/stream.m3u8?_HLS_msn=10&_HLS_part=2", "")
	if resp.StatusCode != 200 || body != "#EXTM3U\n" ||
		resp.Header.Get("Content-Type") != "application/vnd.apple.mpegurl" {
		t.Fatalf("proxy response = %d %q", resp.StatusCode, body)
	}
	if gotPath != "/test/stream.m3u8" || gotQuery != "_HLS_msn=10&_HLS_part=2" {
		t.Fatalf("upstream got path=%q query=%q", gotPath, gotQuery)
	}

	// MediaMTX のリダイレクトは /hls 配下に書き換えて追従できる
	resp, body = do(t, "GET", srv.URL+"/hls/test/index.m3u8", "")
	if resp.StatusCode != 200 || body != "#EXTM3U\n" || resp.Request.URL.Path != "/hls/test/index.m3u8" ||
		gotQuery != "cookieCheck=1" {
		t.Fatalf("redirect not rewritten: %d %q final=%s query=%q", resp.StatusCode, body, resp.Request.URL, gotQuery)
	}

	// 対象外のストリームは中継しない
	if resp, _ := do(t, "GET", srv.URL+"/hls/other/index.m3u8", ""); resp.StatusCode != 404 {
		t.Fatalf("other stream = %d, want 404", resp.StatusCode)
	}
}

func TestHLSProxyUpstreamDown(t *testing.T) {
	srv := newTestServer(t, &fakeExperiment{}, "http://127.0.0.1:1")
	if resp, _ := do(t, "GET", srv.URL+"/hls/test/index.m3u8", ""); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
}
