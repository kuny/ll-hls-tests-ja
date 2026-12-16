// Package experiment は実験（FFmpeg によるテスト映像生成と静止画切り出し）の起動・停止と状態を管理する。
package experiment

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// State は実験の状態。
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateError    State = "error"
)

// Status は API で返す実験状態。
type Status struct {
	Enabled        bool       `json:"enabled"`
	State          State      `json:"state"`
	Error          string     `json:"error,omitempty"`
	StartedAt      *time.Time `json:"startedAt,omitempty"`
	LastSnapshotAt *time.Time `json:"lastSnapshotAt,omitempty"`
}

// Snapshot は切り出した静止画。
type Snapshot struct {
	Data []byte
	At   time.Time
}

// Options は Manager の動作パラメータ。
type Options struct {
	SnapshotInterval  time.Duration
	RestartBackoffMin time.Duration
	RestartBackoffMax time.Duration
	StopTimeout       time.Duration
	// StartupGrace は開始直後、静止画取得の失敗をエラー扱いしない猶予時間。
	// テスト映像の配信が MediaMTX に届く前に切り出し側が接続して失敗するのは正常な動作のため。
	StartupGrace time.Duration
}

// Manager は実験の状態を管理する。並行に安全。
type Manager struct {
	cmds CommandFactory
	log  *slog.Logger
	opts Options
	now  func() time.Time

	opMu sync.Mutex // SetEnabled の直列化

	mu         sync.Mutex
	enabled    bool
	generation uint64
	cancel     context.CancelFunc
	done       chan struct{}
	startedAt  time.Time
	lastErr    string
	snapshot   Snapshot
}

// NewManager は Manager を生成する。
func NewManager(cmds CommandFactory, log *slog.Logger, opts Options) *Manager {
	if opts.StartupGrace == 0 {
		opts.StartupGrace = 15 * time.Second
	}
	return &Manager{cmds: cmds, log: log, opts: opts, now: time.Now}
}

// Status は現在の実験状態を返す。
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()

	st := Status{Enabled: m.enabled, State: StateStopped}
	if !m.snapshot.At.IsZero() {
		t := m.snapshot.At
		st.LastSnapshotAt = &t
	}
	if !m.enabled {
		return st
	}
	t := m.startedAt
	st.StartedAt = &t

	now := m.now()
	freshSnapshot := !m.snapshot.At.Before(m.startedAt) &&
		now.Sub(m.snapshot.At) <= m.staleAfter()
	switch {
	case m.lastErr != "":
		st.State, st.Error = StateError, m.lastErr
	case freshSnapshot:
		st.State = StateRunning
	case now.Sub(m.startedAt) < m.opts.StartupGrace:
		st.State = StateStarting
	default:
		st.State = StateError
		st.Error = "静止画を取得できていません（MediaMTX への配信を確認してください）"
	}
	return st
}

// staleAfter は静止画がこの時間更新されなければ異常とみなす時間。
func (m *Manager) staleAfter() time.Duration {
	d := 5 * m.opts.SnapshotInterval
	if d < 5*time.Second {
		d = 5 * time.Second
	}
	return d
}

// Snapshot は最新の静止画を返す。まだ取得していない場合は ok=false。
func (m *Manager) Snapshot() (Snapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshot, m.snapshot.Data != nil
}

// SetEnabled は実験を開始・停止する。停止時は FFmpeg の終了を待ってから戻る。
func (m *Manager) SetEnabled(ctx context.Context, enabled bool) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if enabled {
		m.start()
		return m.Status(), nil
	}
	if err := m.stop(ctx); err != nil {
		return m.Status(), err
	}
	return m.Status(), nil
}

func (m *Manager) start() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.enabled {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.enabled = true
	m.generation++
	m.cancel = cancel
	m.done = make(chan struct{})
	m.startedAt = m.now()
	m.lastErr = ""
	gen := m.generation

	m.log.Info("実験を開始します", "generation", gen)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		m.supervise(ctx, gen, "generator", m.cmds.GeneratorCommand, nil)
	}()
	go func() {
		defer wg.Done()
		m.supervise(ctx, gen, "snapshot", m.cmds.SnapshotCommand, m.readSnapshots)
	}()
	done := m.done
	go func() {
		wg.Wait()
		close(done)
	}()
}

func (m *Manager) stop(ctx context.Context) error {
	m.mu.Lock()
	if !m.enabled {
		m.mu.Unlock()
		return nil
	}
	m.enabled = false
	m.lastErr = ""
	cancel, done := m.cancel, m.done
	m.mu.Unlock()

	m.log.Info("実験を停止します")
	cancel()
	select {
	case <-done:
		m.log.Info("実験を停止しました")
		return nil
	case <-ctx.Done():
		return fmt.Errorf("FFmpeg の停止待ちが中断されました: %w", ctx.Err())
	}
}

// supervise はプロセスを起動し、異常終了した場合はバックオフしながら再起動する。
// stdoutHandler が nil でなければ標準出力を渡して処理させる。
func (m *Manager) supervise(
	ctx context.Context, gen uint64, name string,
	mkCmd func(context.Context) *exec.Cmd,
	stdoutHandler func(gen uint64, r io.Reader),
) {
	log := m.log.With("process", name)
	backoff := m.opts.RestartBackoffMin
	for ctx.Err() == nil {
		began := m.now()
		err := m.runOnce(ctx, gen, log, mkCmd, stdoutHandler)
		if ctx.Err() != nil {
			return // 停止要求による終了
		}
		msg := fmt.Sprintf("%s プロセスが終了しました: %v", name, err)
		if m.inStartupGrace(gen) {
			log.Info(msg+"（起動処理中のため再試行します）", "retryIn", backoff)
		} else {
			log.Error(msg, "retryIn", backoff)
			m.setError(gen, msg)
		}
		if m.now().Sub(began) > 30*time.Second {
			backoff = m.opts.RestartBackoffMin // 長く動いていた場合はバックオフをリセット
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, m.opts.RestartBackoffMax)
	}
}

func (m *Manager) runOnce(
	ctx context.Context, gen uint64, log *slog.Logger,
	mkCmd func(context.Context) *exec.Cmd,
	stdoutHandler func(gen uint64, r io.Reader),
) error {
	cmd := mkCmd(ctx)
	// 停止時はまず SIGINT で FFmpeg に正常終了させ、StopTimeout 経過後に強制終了する。
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = m.opts.StopTimeout

	stderr := &lastLineWriter{log: log}
	cmd.Stderr = stderr
	var stdout io.ReadCloser
	if stdoutHandler != nil {
		var err error
		if stdout, err = cmd.StdoutPipe(); err != nil {
			return err
		}
	}
	log.Debug("プロセスを起動します", "cmd", cmd.String())
	if err := cmd.Start(); err != nil {
		return err
	}
	log.Info("プロセスを起動しました", "pid", cmd.Process.Pid)
	if stdoutHandler != nil {
		stdoutHandler(gen, stdout)
		// 読み取りが異常で終わった場合でもプロセスを確実に終了させる。
		_, _ = io.Copy(io.Discard, stdout)
	}
	err := cmd.Wait()
	if err == nil {
		err = errors.New("予期せず正常終了しました")
	}
	if line := stderr.summary(); line != "" {
		err = fmt.Errorf("%w (%s)", err, line)
	}
	return err
}

// readSnapshots は FFmpeg の標準出力から JPEG を読み続け、最新の静止画として保持する。
func (m *Manager) readSnapshots(gen uint64, r io.Reader) {
	br := bufio.NewReaderSize(r, 256<<10)
	for {
		img, err := readJPEG(br)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
				m.log.Warn("静止画の読み取りに失敗しました", "error", err)
			}
			return
		}
		m.setSnapshot(gen, img)
	}
}

func (m *Manager) setSnapshot(gen uint64, img []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen != m.generation || !m.enabled {
		return
	}
	data := make([]byte, len(img))
	copy(data, img)
	m.snapshot = Snapshot{Data: data, At: m.now()}
	if m.lastErr != "" {
		m.log.Info("静止画の取得が回復しました")
		m.lastErr = ""
	}
}

func (m *Manager) setError(gen uint64, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen != m.generation || !m.enabled {
		return
	}
	m.lastErr = msg
}

func (m *Manager) inStartupGrace(gen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return gen == m.generation &&
		m.snapshot.At.Before(m.startedAt) &&
		m.now().Sub(m.startedAt) < m.opts.StartupGrace
}

// errorLinePattern は FFmpeg の出力のうち、異常終了の原因を示す可能性が高い行に一致する。
var errorLinePattern = regexp.MustCompile(`(?i)error|fail|refused|not found|invalid|denied|unreachable|timed? ?out`)

// lastLineWriter は FFmpeg の標準エラー出力を行単位でログに出力し、
// 終了理由の表示用に最初のエラー行と最後の行を保持する。
type lastLineWriter struct {
	log      *slog.Logger
	mu       sync.Mutex
	partial  []byte
	line     string
	firstErr string
}

func (w *lastLineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := strings.IndexAny(string(w.partial), "\r\n")
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
		if line != "" && !strings.HasPrefix(line, "Last message repeated") {
			w.line = line
			if w.firstErr == "" && errorLinePattern.MatchString(line) {
				w.firstErr = line
			}
			w.log.Warn("ffmpeg: " + line)
		}
	}
	if len(w.partial) > 4096 { // 改行のない巨大な出力に備える
		w.partial = w.partial[:0]
	}
	return len(p), nil
}

// summary は終了理由として表示する行を返す。最初のエラー行を優先し、なければ最後の行を返す。
func (w *lastLineWriter) summary() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.firstErr != "" {
		return w.firstErr
	}
	if s := strings.TrimSpace(string(w.partial)); s != "" {
		return s
	}
	return w.line
}
