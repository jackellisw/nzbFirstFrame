// Package profiler runs first-frame and seek measurements across the stack.
package profiler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/result"
	"github.com/jackellisw/nzbfirstframe/internal/version"
)

// Mode selects which measurements to run.
type Mode string

const (
	ModeAll     Mode = "all"     // startup, then seeks
	ModeStartup Mode = "startup" // time to first frame from a cold open
	ModeSeek    Mode = "seek"    // time to first frame after seeking to each seek point
)

func (m Mode) Startup() bool { return m == ModeAll || m == ModeStartup }
func (m Mode) Seek() bool    { return m == ModeAll || m == ModeSeek }

// Options configures a profiling run.
type Options struct {
	Config *config.Config // finalized and validated
	Mode   Mode
	Logger *slog.Logger
	// Progress receives a status line per measurement; nil disables it.
	Progress io.Writer
	// Live rewrites the status line in place (Progress is a terminal).
	Live bool
	// Width is the terminal's width in columns; the live line is cut to
	// fit, since a wrapped line can't be rewritten in place. 0 means 80.
	Width int
}

// Run executes the profile described by opts. Failed measurements are
// recorded as samples with an error; Run itself fails only when the run
// can't proceed at all (e.g. ffmpeg is missing, or ctx is cancelled).
//
// When ctx is cancelled Run stops promptly and returns the samples measured
// so far together with ctx.Err().
func Run(ctx context.Context, opts Options) (*result.Report, error) {
	cfg := opts.Config
	log := cmp.Or(opts.Logger, slog.New(slog.DiscardHandler))
	redact := secretRedactor(cfg)
	r := &runner{
		cfg:      cfg,
		log:      log,
		redact:   redact,
		drivers:  newDrivers(cfg, log, redact),
		progress: progress{w: opts.Progress, live: opts.Live, width: cmp.Or(opts.Width, 80)},
	}
	if cfg.Profile.ColdCache {
		r.rc = &rcClient{cfg: cfg.Rclone, log: log}
	}
	if err := r.preflight(ctx); err != nil {
		return nil, err
	}

	p := cfg.Profile
	rep := &result.Report{
		Tool:    version.String(),
		Started: time.Now(),
		Settings: result.Settings{
			Iterations: p.Iterations,
			Warmup:     p.Warmup,
			Timeout:    result.Millis(p.Timeout.D()),
			Cooldown:   result.Millis(p.Cooldown.D()),
			ColdCache:  p.ColdCache,
		},
		Layers: slices.DeleteFunc(slices.Clone(config.AllLayers), func(l config.Layer) bool { return !cfg.HasLayer(l) }),
	}
	plan := probePlan(opts.Mode, p.SeekPoints)
	for _, pp := range plan {
		rep.Probes = append(rep.Probes, pp.probe)
	}

	err := r.run(ctx, rep, plan)
	r.progress.clear()
	rep.Finished = time.Now()
	return rep, err
}

// plannedProbe is a probe and the seek point it resolves from.
type plannedProbe struct {
	probe result.Probe
	seek  *config.SeekPoint // nil for startup
}

// probePlan lists the probes in measurement order: startup, then each
// distinct seek point.
func probePlan(m Mode, points []config.SeekPoint) []plannedProbe {
	var out []plannedProbe
	if m.Startup() {
		out = append(out, plannedProbe{probe: result.Probe{Kind: result.Startup}})
	}
	if m.Seek() {
		for i := range points {
			pr := result.Probe{Kind: result.Seek, Point: points[i].String()}
			if !slices.ContainsFunc(out, func(x plannedProbe) bool { return x.probe == pr }) {
				out = append(out, plannedProbe{probe: pr, seek: &points[i]})
			}
		}
	}
	return out
}

// cell is one (target, layer, probe) combination, which gets warmup runs
// and then the recorded iterations.
type cell struct {
	name   string
	target config.Target
	layer  config.Layer
	probe  result.Probe
	at     position
}

func (c cell) labels() []string { return []string{string(c.layer), c.name, c.probe.String()} }

type runner struct {
	cfg      *config.Config
	log      *slog.Logger
	redact   func(string) string
	drivers  map[config.Layer]driver
	rc       *rcClient // set when every run starts with a cold cache
	progress progress
	ran      bool // a run has happened, so the next one cools down first
}

// preflight fails early when a selected layer can't be measured at all.
func (r *runner) preflight(ctx context.Context) error {
	var errs []error
	if slices.ContainsFunc(r.cfg.Profile.Layers, r.usesFFmpeg) {
		for _, tool := range []struct{ key, bin string }{
			{"tools.ffmpeg", r.cfg.Tools.FFmpeg},
			{"tools.ffprobe", r.cfg.Tools.FFprobe},
		} {
			if _, err := exec.LookPath(tool.bin); err != nil {
				errs = append(errs, fmt.Errorf("%s: %s not found (install ffmpeg or set %s)", tool.key, tool.bin, tool.key))
			}
		}
	}
	if r.rc != nil {
		ctx, cancel := context.WithTimeout(ctx, r.cfg.Profile.Timeout.D())
		defer cancel()
		if err := r.rc.noop(ctx); err != nil {
			errs = append(errs, fmt.Errorf("profile.cold_cache: rclone rc at %s is unreachable: %s", r.cfg.Rclone.RCURL, r.redact(err.Error())))
		} else if full, err := r.rc.cachesReads(ctx); err != nil {
			r.log.Debug("vfs/stats unavailable; can't tell whether rclone caches file data", "err", r.redact(err.Error()))
		} else if full {
			r.log.Warn("rclone runs with --vfs-cache-mode full: cold_cache forgets directory entries but can't evict cached file data, so repeat reads may be served from rclone's disk cache")
		}
	}
	return errors.Join(errs...)
}

func (r *runner) usesFFmpeg(l config.Layer) bool {
	_, ok := r.drivers[l].(*ffmpegDriver)
	return ok
}

func (r *runner) run(ctx context.Context, rep *result.Report, plan []plannedProbe) error {
	for _, t := range r.cfg.Targets {
		name := t.Name // config.ApplyDerived names every target
		runtime := r.runtime(ctx, name, t)
		if err := ctx.Err(); err != nil {
			return err
		}
		rep.Targets = append(rep.Targets, result.Target{Name: name, Runtime: result.Millis(runtime)})
		for _, l := range r.cfg.Profile.Layers {
			for _, pp := range plan {
				c := cell{name: name, target: t, layer: l, probe: pp.probe, at: position{seek: pp.seek, runtime: runtime}}
				if err := r.measureCell(ctx, rep, c); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// runtime probes the target's duration through the selected ffmpeg layers in
// order, stopping at the first that answers. Zero means unknown.
func (r *runner) runtime(ctx context.Context, name string, t config.Target) time.Duration {
	for _, l := range r.cfg.Profile.Layers {
		ff, ok := r.drivers[l].(*ffmpegDriver)
		if !ok {
			continue
		}
		r.progress.status(string(l), name, "probing runtime")
		pctx, cancel := context.WithTimeout(ctx, r.cfg.Profile.Timeout.D())
		d, err := ff.runtime(pctx, t)
		cancel()
		if err == nil {
			r.log.Debug("runtime", "target", name, "layer", l, "runtime", d)
			return d
		}
		if ctx.Err() != nil {
			return 0
		}
		r.progress.clear()
		r.log.Warn("runtime probe failed", "target", name, "layer", l, "err", r.redact(err.Error()))
	}
	return 0
}

// measureCell runs the cell's warmups and iterations, recording each
// iteration as a sample.
func (r *runner) measureCell(ctx context.Context, rep *result.Report, c cell) error {
	p := r.cfg.Profile
	off, _ := c.at.offset() // zero when it can't be resolved; the runs say why
	var samples []result.Sample
	last := ""
	for run := 1; run <= p.Warmup+p.Iterations; run++ {
		step := fmt.Sprintf("run %d/%d", run-p.Warmup, p.Iterations)
		if run <= p.Warmup {
			step = fmt.Sprintf("warmup %d/%d", run, p.Warmup)
		}
		r.progress.status(append(c.labels(), step+last)...)

		d, err := r.runOnce(ctx, c)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		last = " · last " + ms(d)
		if err != nil {
			last = " · last failed"
		}
		if run <= p.Warmup {
			continue
		}
		s := result.Sample{Target: c.name, Layer: c.layer, Probe: c.probe, Offset: result.Millis(off), Iteration: run - p.Warmup}
		if err != nil {
			s.Error = r.redact(err.Error())
		} else {
			s.Latency = result.Millis(d)
		}
		samples = append(samples, s)
		rep.Samples = append(rep.Samples, s)
	}
	r.progress.done(c, samples)
	return nil
}

// runOnce cools down after the previous run, flushes the cache when asked,
// and measures once within the per-run timeout.
func (r *runner) runOnce(ctx context.Context, c cell) (time.Duration, error) {
	if r.ran {
		if err := sleep(ctx, r.cfg.Profile.Cooldown.D()); err != nil {
			return 0, err
		}
	}
	r.ran = true
	timeout := r.cfg.Profile.Timeout.D()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d, err := r.attempt(ctx, c)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 0, fmt.Errorf("timed out after %s", timeout)
	}
	return d, err
}

func (r *runner) attempt(ctx context.Context, c cell) (time.Duration, error) {
	if r.rc != nil && c.target.Path != "" {
		if err := r.rc.forget(ctx, c.target.Path); err != nil {
			return 0, fmt.Errorf("cold cache: %w", err)
		}
	}
	return r.drivers[c.layer].measure(ctx, c.target, c.at)
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// secretRedactor masks configured secrets, raw or in any of the URL escapings
// the drivers use, so they never reach a log line or a report.
func secretRedactor(cfg *config.Config) func(string) string {
	var pairs []string
	for _, s := range []string{cfg.Jellyfin.APIKey, cfg.Infinidysk.Password, cfg.Usenet.Password, cfg.Rclone.RCPassword} {
		if s != "" {
			userinfo := strings.TrimPrefix(url.UserPassword("", s).String(), ":")
			pairs = append(pairs, s, "***", url.QueryEscape(s), "***", url.PathEscape(s), "***", userinfo, "***")
		}
	}
	return strings.NewReplacer(pairs...).Replace
}
