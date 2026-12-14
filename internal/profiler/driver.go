package profiler

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
)

// A driver measures one layer: it opens a target at a position and returns
// how long the first frame (or, for usenet, the first article) took. It times
// only the measured work, not setup such as parsing an NZB.
type driver interface {
	measure(ctx context.Context, t config.Target, at position) (time.Duration, error)
}

// newDrivers builds the driver for every known layer. jellyfin, rclone and
// infinidysk are all measured with ffmpeg and differ only in the input they
// hand it; usenet speaks NNTP.
func newDrivers(cfg *config.Config, log *slog.Logger, redact func(string) string) map[config.Layer]driver {
	ff := func(input func(config.Target) string, inputOpts ...string) *ffmpegDriver {
		return &ffmpegDriver{tools: cfg.Tools, input: input, inputOpts: inputOpts, log: log, redact: redact}
	}
	var dyskOpts []string
	if cfg.Infinidysk.Username != "" {
		// Send credentials up front, as rclone does, rather than paying for a
		// 401 challenge on every open.
		dyskOpts = []string{"-auth_type", "basic"}
	}
	return map[config.Layer]driver{
		config.LayerJellyfin:   ff(jellyfinInput(cfg.Jellyfin)),
		config.LayerRclone:     ff(rcloneInput(cfg.Rclone)),
		config.LayerInfinidysk: ff(infinidyskInput(cfg.Infinidysk), dyskOpts...),
		config.LayerUsenet:     &nntpDriver{cfg: cfg.Usenet, log: log, nzbs: map[string]nzbChoice{}},
	}
}

// jellyfinInput streams the original file through Jellyfin's API.
func jellyfinInput(c config.JellyfinConfig) func(config.Target) string {
	base := strings.TrimRight(c.URL, "/")
	return func(t config.Target) string {
		q := url.Values{"static": {"true"}, "api_key": {c.APIKey}}
		return base + "/Videos/" + url.PathEscape(t.JellyfinItemID) + "/stream?" + q.Encode()
	}
}

// rcloneInput reads the file from the rclone mount.
func rcloneInput(c config.RcloneConfig) func(config.Target) string {
	return func(t config.Target) string { return filepath.Join(c.MountPath, t.Path) }
}

// infinidyskInput reads the file over HTTP straight from infinidysk.
func infinidyskInput(c config.InfinidyskConfig) func(config.Target) string {
	u, _ := url.Parse(c.URL) // validated by config.Validate
	if c.Username != "" {
		u.User = url.UserPassword(c.Username, c.Password)
	}
	base := strings.TrimRight(u.String(), "/")
	return func(t config.Target) string {
		segs := strings.Split(t.Path, "/")
		for i, s := range segs {
			segs[i] = url.PathEscape(s)
		}
		return base + "/" + strings.Join(segs, "/")
	}
}

// position is where a probe opens a target: the start, or a seek point
// resolved against the target's runtime (zero when it couldn't be probed).
type position struct {
	seek    *config.SeekPoint // nil for startup
	runtime time.Duration
}

var errNoRuntime = errors.New("runtime unknown (ffprobe failed)")

// offset is the absolute position in the media.
func (p position) offset() (time.Duration, error) {
	switch {
	case p.seek == nil:
		return 0, nil
	case p.seek.IsPercent && p.runtime == 0:
		return 0, fmt.Errorf("can't resolve %s: %w", p.seek, errNoRuntime)
	}
	return p.seek.Resolve(p.runtime), nil
}

// fraction is the position as a share of the runtime, in [0, 1]. Percent
// seek points need no runtime.
func (p position) fraction() (float64, error) {
	switch {
	case p.seek == nil:
		return 0, nil
	case p.seek.IsPercent:
		return p.seek.Percent / 100, nil
	case p.runtime == 0:
		return 0, fmt.Errorf("can't place %s in the NZB: %w", p.seek, errNoRuntime)
	}
	return min(1, float64(p.seek.Offset)/float64(p.runtime)), nil
}

// ffmpegDriver times ffmpeg decoding the first video frame of its input.
type ffmpegDriver struct {
	tools     config.ToolsConfig
	input     func(config.Target) string
	inputOpts []string // options that apply to opening the input
	log       *slog.Logger
	redact    func(string) string
}

func (f *ffmpegDriver) measure(ctx context.Context, t config.Target, at position) (time.Duration, error) {
	off, err := at.offset()
	if err != nil {
		return 0, err
	}
	// -progress reports the frame count, so a seek past the end, which ffmpeg
	// treats as success, isn't recorded as a latency.
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-progress", "pipe:1"}
	if at.seek != nil {
		args = append(args, "-ss", strconv.FormatFloat(off.Seconds(), 'f', 3, 64))
	}
	args = append(args, f.inputOpts...)
	args = append(args, "-i", f.input(t), "-map", "0:v:0", "-frames:v", "1", "-f", "null", "-")

	start := time.Now()
	stdout, err := f.run(ctx, f.tools.FFmpeg, args)
	elapsed := time.Since(start)
	if err != nil {
		return 0, err
	}
	if framesDecoded(stdout) < 1 {
		return 0, fmt.Errorf("no video frame decoded at %s", off)
	}
	return elapsed, nil
}

// runtime probes the duration of the target's media with ffprobe.
func (f *ffmpegDriver) runtime(ctx context.Context, t config.Target) (time.Duration, error) {
	args := append([]string{"-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0"}, f.inputOpts...)
	out, err := f.run(ctx, f.tools.FFprobe, append(args, f.input(t)))
	if err != nil {
		return 0, err
	}
	secs, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || secs <= 0 {
		return 0, fmt.Errorf("ffprobe reported no duration (%q)", strings.TrimSpace(string(out)))
	}
	return time.Duration(secs * float64(time.Second)), nil
}

// run executes a tool and returns its stdout. A failure carries the tool's
// stderr, trimmed to one line.
func (f *ffmpegDriver) run(ctx context.Context, bin string, args []string) ([]byte, error) {
	f.log.Debug("exec", "cmd", f.redact(bin+" "+strings.Join(args, " ")))
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if line := lastLine(stderr.Bytes()); line != "" {
			return nil, fmt.Errorf("%s: %s", filepath.Base(bin), line)
		}
		return nil, fmt.Errorf("%s: %w", filepath.Base(bin), err)
	}
	return stdout.Bytes(), nil
}

// logPrefix matches the "[in#0 @ 0x55d1c0e0]" context ffmpeg puts on lines.
var logPrefix = regexp.MustCompile(`^\[[^\]]* @ 0x[0-9a-f]+\]\s*`)

// lastLine returns the last non-empty line of ffmpeg's stderr, which carries
// the cause. ffprobe's may echo the input URL; callers redact it.
func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return logPrefix.ReplaceAllString(strings.TrimSpace(lines[len(lines)-1]), "")
}

// framesDecoded reads the final frame= count from ffmpeg's -progress output.
func framesDecoded(progress []byte) int {
	n := 0
	sc := bufio.NewScanner(bytes.NewReader(progress))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "frame="); ok {
			n, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	return n
}
