package experiment

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kuny/ll-hls-tests-ja/liveserver/internal/config"
)

// TestHelperProcess は FFmpeg の代わりに起動される補助プロセス。
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("EXPERIMENT_HELPER_MODE")
	if mode == "" {
		return
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	switch mode {
	case "sleep":
		<-sig
	case "jpeg":
		img := makeJPEG(t, 42)
		tick := time.NewTicker(20 * time.Millisecond)
		for {
			select {
			case <-sig:
				os.Exit(0)
			case <-tick.C:
				if _, err := os.Stdout.Write(img); err != nil {
					os.Exit(1)
				}
			}
		}
	case "fail":
		fmt.Fprintln(os.Stderr, "Connection refused")
		os.Exit(1)
	case "ignore-sigint":
		signal.Ignore(os.Interrupt)
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

type fakeCommands struct {
	mu        sync.Mutex
	generator string
	snapshot  string
	starts    map[string]int
}

func (f *fakeCommands) cmd(ctx context.Context, name, mode string) *exec.Cmd {
	f.mu.Lock()
	if f.starts == nil {
		f.starts = map[string]int{}
	}
	f.starts[name]++
	f.mu.Unlock()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "EXPERIMENT_HELPER_MODE="+mode)
	return cmd
}

func (f *fakeCommands) GeneratorCommand(ctx context.Context) *exec.Cmd {
	return f.cmd(ctx, "generator", f.generator)
}

func (f *fakeCommands) SnapshotCommand(ctx context.Context) *exec.Cmd {
	return f.cmd(ctx, "snapshot", f.snapshot)
}

func (f *fakeCommands) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts[name]
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testOptions() Options {
	return Options{
		SnapshotInterval:  100 * time.Millisecond,
		RestartBackoffMin: 20 * time.Millisecond,
		RestartBackoffMax: 50 * time.Millisecond,
		StopTimeout:       500 * time.Millisecond,
		StartupGrace:      time.Hour,
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestManagerStartStop(t *testing.T) {
	cmds := &fakeCommands{generator: "sleep", snapshot: "jpeg"}
	m := NewManager(cmds, testLogger(), testOptions())

	if st := m.Status(); st.Enabled || st.State != StateStopped {
		t.Fatalf("initial status = %+v", st)
	}
	if _, ok := m.Snapshot(); ok {
		t.Fatal("snapshot should not exist before start")
	}

	st, err := m.SetEnabled(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.State != StateStarting {
		t.Fatalf("status after start = %+v", st)
	}
	waitFor(t, 5*time.Second, func() bool { return m.Status().State == StateRunning })

	snap, ok := m.Snapshot()
	if !ok || len(snap.Data) < 4 || snap.Data[0] != 0xFF || snap.Data[1] != 0xD8 {
		t.Fatalf("invalid snapshot: ok=%v len=%d", ok, len(snap.Data))
	}

	// 二重開始はプロセスを増やさない
	if _, err := m.SetEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if n := cmds.count("generator"); n != 1 {
		t.Fatalf("generator started %d times", n)
	}

	st, err = m.SetEnabled(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.State != StateStopped || st.Error != "" {
		t.Fatalf("status after stop = %+v", st)
	}
	// 停止後は静止画が更新されない
	before, _ := m.Snapshot()
	time.Sleep(100 * time.Millisecond)
	after, _ := m.Snapshot()
	if !before.At.Equal(after.At) {
		t.Fatal("snapshot updated after stop")
	}
	// 停止中の停止は何もしない
	if _, err := m.SetEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

func TestManagerReportsErrorsAndRestarts(t *testing.T) {
	cmds := &fakeCommands{generator: "fail", snapshot: "sleep"}
	opts := testOptions()
	opts.StartupGrace = time.Nanosecond
	m := NewManager(cmds, testLogger(), opts)
	if _, err := m.SetEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	defer m.SetEnabled(context.Background(), false)

	waitFor(t, 5*time.Second, func() bool { return strings.Contains(m.Status().Error, "generator") })
	st := m.Status()
	if !strings.Contains(st.Error, "generator") || !strings.Contains(st.Error, "Connection refused") {
		t.Fatalf("error message = %q", st.Error)
	}
	waitFor(t, 5*time.Second, func() bool { return cmds.count("generator") >= 3 })
}

func TestManagerStartupGraceSuppressesErrors(t *testing.T) {
	cmds := &fakeCommands{generator: "sleep", snapshot: "fail"}
	m := NewManager(cmds, testLogger(), testOptions())
	if _, err := m.SetEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	defer m.SetEnabled(context.Background(), false)

	waitFor(t, 5*time.Second, func() bool { return cmds.count("snapshot") >= 2 })
	if st := m.Status(); st.State != StateStarting {
		t.Fatalf("status during startup grace = %+v", st)
	}
}

func TestManagerStaleSnapshotIsError(t *testing.T) {
	cmds := &fakeCommands{generator: "sleep", snapshot: "sleep"}
	opts := testOptions()
	opts.StartupGrace = time.Nanosecond
	m := NewManager(cmds, testLogger(), opts)
	if _, err := m.SetEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	defer m.SetEnabled(context.Background(), false)
	time.Sleep(10 * time.Millisecond)
	st := m.Status()
	if st.State != StateError || !strings.Contains(st.Error, "静止画") {
		t.Fatalf("status = %+v", st)
	}
}

func TestManagerKillsUnresponsiveProcess(t *testing.T) {
	cmds := &fakeCommands{generator: "ignore-sigint", snapshot: "sleep"}
	m := NewManager(cmds, testLogger(), testOptions())
	if _, err := m.SetEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // シグナルハンドラの設定を待つ
	start := time.Now()
	if _, err := m.SetEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stop took %v", d)
	}
}

func TestFFmpegArgs(t *testing.T) {
	cfg := &config.Config{
		RTSPURL: "rtsp://mediamtx:8554/test", RTSPTransport: "tcp", FFmpegPath: "ffmpeg",
		VideoWidth: 1280, VideoHeight: 720, VideoFPS: 30, VideoGOP: 30,
		VideoBitrate: "2500k", X264Preset: "veryfast",
		SnapshotInterval: time.Second, SnapshotQuality: 5,
	}
	f, err := NewFFmpeg(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gen := f.GeneratorArgs()
	for _, want := range [][]string{
		{"-i", "testsrc2=size=1280x720:rate=30"},
		{"-c:v", "libx264"},
		{"-g", "30"},
		{"-keyint_min", "30"},
		{"-bf", "0"},
		{"-f", "rtsp"},
	} {
		if !containsSeq(gen, want) {
			t.Errorf("generator args missing %v: %v", want, gen)
		}
	}
	if gen[len(gen)-1] != cfg.RTSPURL {
		t.Errorf("generator output = %s", gen[len(gen)-1])
	}
	snap := f.SnapshotArgs()
	for _, want := range [][]string{
		{"-i", cfg.RTSPURL},
		{"-vf", "fps=1000/1000"},
		{"-f", "image2pipe"},
	} {
		if !containsSeq(snap, want) {
			t.Errorf("snapshot args missing %v: %v", want, snap)
		}
	}
	data, err := os.ReadFile(f.overlayPath)
	if err != nil || !strings.Contains(string(data), "localtime") {
		t.Errorf("overlay text not written: %v %q", err, data)
	}
}

func TestNewFFmpegRejectsUnsafePaths(t *testing.T) {
	cfg := &config.Config{FontFile: "/fonts/a:b.ttf"}
	if _, err := NewFFmpeg(cfg, t.TempDir()); err == nil {
		t.Fatal("expected error for font path containing ':'")
	}
}

func containsSeq(s, seq []string) bool {
	for i := range s {
		if i+len(seq) <= len(s) && slices.Equal(s[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

func TestLastLineWriterSummary(t *testing.T) {
	w := &lastLineWriter{log: testLogger()}
	_, _ = io.WriteString(w, "[h264] Missing reference picture\n[tcp] Failed to resolve hostname mediamtx\nLast message repeated 1 times\n")
	_, _ = io.WriteString(w, "Error opening output files: I/O er")
	if got := w.summary(); got != "[tcp] Failed to resolve hostname mediamtx" {
		t.Fatalf("summary = %q", got)
	}
	w2 := &lastLineWriter{log: testLogger()}
	_, _ = io.WriteString(w2, "just info\r\nlast line\n")
	if got := w2.summary(); got != "last line" {
		t.Fatalf("summary = %q", got)
	}
}
