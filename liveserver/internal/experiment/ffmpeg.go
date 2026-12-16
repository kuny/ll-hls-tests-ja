package experiment

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kuny/ll-hls-tests-ja/liveserver/internal/config"
)

// CommandFactory は実験で使用する外部プロセスを生成する。
type CommandFactory interface {
	// GeneratorCommand はテスト映像を生成し RTSP で配信するコマンドを返す。
	GeneratorCommand(ctx context.Context) *exec.Cmd
	// SnapshotCommand は配信中の映像から JPEG を切り出し、標準出力に連続して書き出すコマンドを返す。
	SnapshotCommand(ctx context.Context) *exec.Cmd
}

// overlayText は映像に焼き込む文字列（drawtext の textfile として使用する）。
// localtime の %3N でミリ秒まで表示し、ブラウザ側の時計と比較して遅延を測れるようにする。
const overlayText = "%{localtime:%Y-%m-%d %H\\:%M\\:%S.%3N}\nLL-HLS TEST  frame %{n}"

// FFmpeg は FFmpeg を使った CommandFactory の実装。
type FFmpeg struct {
	cfg         *config.Config
	overlayPath string
}

// NewFFmpeg は FFmpeg コマンドファクトリを生成する。drawtext 用のテキストファイルを workDir に書き出す。
func NewFFmpeg(cfg *config.Config, workDir string) (*FFmpeg, error) {
	overlayPath := filepath.Join(workDir, "overlay.txt")
	for _, p := range []string{overlayPath, cfg.FontFile} {
		if strings.ContainsAny(p, `\':,;[]=`) {
			return nil, fmt.Errorf("パス %q に FFmpeg フィルタで使用できない文字が含まれています", p)
		}
	}
	if cfg.FontFile != "" {
		if _, err := os.Stat(cfg.FontFile); err != nil {
			return nil, fmt.Errorf("フォントファイルを参照できません: %w", err)
		}
	}
	if err := os.WriteFile(overlayPath, []byte(overlayText), 0o644); err != nil {
		return nil, fmt.Errorf("オーバーレイ用テキストを書き出せません: %w", err)
	}
	return &FFmpeg{cfg: cfg, overlayPath: overlayPath}, nil
}

// GeneratorArgs はテスト映像生成用の FFmpeg 引数を返す。
func (f *FFmpeg) GeneratorArgs() []string {
	c := f.cfg
	fontSize := c.VideoHeight / 15
	drawtext := fmt.Sprintf(
		"drawtext=textfile=%s:fontsize=%d:fontcolor=white:box=1:boxcolor=black@0.6:boxborderw=%d:line_spacing=%d:x=(w-text_w)/2:y=(h-text_h)/2",
		f.overlayPath, fontSize, fontSize/4, fontSize/4,
	)
	if c.FontFile != "" {
		drawtext += ":fontfile=" + c.FontFile
	}
	gop := strconv.Itoa(c.VideoGOP)
	return []string{
		"-hide_banner", "-nostdin", "-loglevel", "warning",
		"-re",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=%d", c.VideoWidth, c.VideoHeight, c.VideoFPS),
		"-vf", drawtext,
		"-an",
		"-c:v", "libx264",
		"-preset", c.X264Preset,
		"-tune", "zerolatency",
		"-profile:v", "main",
		"-pix_fmt", "yuv420p",
		"-r", strconv.Itoa(c.VideoFPS),
		"-g", gop,
		"-keyint_min", gop,
		"-sc_threshold", "0",
		"-bf", "0",
		"-b:v", c.VideoBitrate,
		"-maxrate", c.VideoBitrate,
		"-bufsize", c.VideoBitrate,
		"-f", "rtsp",
		"-rtsp_transport", c.RTSPTransport,
		c.RTSPURL,
	}
}

// SnapshotArgs は静止画切り出し用の FFmpeg 引数を返す。
func (f *FFmpeg) SnapshotArgs() []string {
	c := f.cfg
	return []string{
		"-hide_banner", "-nostdin", "-loglevel", "warning",
		"-fflags", "nobuffer",
		"-flags", "low_delay",
		"-rtsp_transport", c.RTSPTransport,
		"-i", c.RTSPURL,
		"-an",
		"-vf", "fps=" + fpsForInterval(c.SnapshotInterval),
		"-c:v", "mjpeg",
		"-q:v", strconv.Itoa(c.SnapshotQuality),
		"-flush_packets", "1",
		"-f", "image2pipe",
		"pipe:1",
	}
}

// fpsForInterval は更新間隔を fps フィルタ用の有理数表現に変換する（例: 1s → 1000/1000）。
func fpsForInterval(d time.Duration) string {
	ms := d.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return fmt.Sprintf("1000/%d", ms)
}

// GeneratorCommand は CommandFactory の実装。
func (f *FFmpeg) GeneratorCommand(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, f.cfg.FFmpegPath, f.GeneratorArgs()...)
}

// SnapshotCommand は CommandFactory の実装。
func (f *FFmpeg) SnapshotCommand(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, f.cfg.FFmpegPath, f.SnapshotArgs()...)
}
