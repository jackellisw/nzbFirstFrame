package profiler_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/profiler"
	"github.com/jackellisw/nzbfirstframe/internal/result"
)

func cellSamples(rep *result.Report, layer config.Layer, p result.Probe) []result.Sample {
	var out []result.Sample
	for _, s := range rep.Samples {
		if s.Layer == layer && s.Probe == p {
			out = append(out, s)
		}
	}
	return out
}

func near(got, want, tol time.Duration) bool { return got > want-tol && got < want+tol }

func TestRunMeasuresEveryCellOfTheStack(t *testing.T) {
	s := newFakeStack(t)
	var progress, log bytes.Buffer
	rep, err := profiler.Run(t.Context(), profiler.Options{
		Config: s.cfg, Mode: profiler.ModeAll, Progress: &progress,
		Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(log.String(), "ffmpeg") {
		t.Errorf("debug log doesn't show the commands run:\n%s", log.String())
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "vfs-cache-mode full") {
		t.Errorf("want a warning that rclone's disk cache survives cold_cache:\n%.2000s", log.String())
	}
	for _, secret := range []string{apiKey, dyskPass, newsPass, rcPass} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("debug log leaks secret %q", secret)
		}
	}

	if !slices.Equal(rep.Layers, config.AllLayers) {
		t.Errorf("layers = %v, want %v", rep.Layers, config.AllLayers)
	}
	wantProbes := []result.Probe{
		{Kind: result.Startup},
		{Kind: result.Seek, Point: "10%"}, {Kind: result.Seek, Point: "50%"},
		{Kind: result.Seek, Point: "90%"}, {Kind: result.Seek, Point: "4s"},
	}
	if !slices.Equal(rep.Probes, wantProbes) {
		t.Errorf("probes = %v, want %v", rep.Probes, wantProbes)
	}
	if len(rep.Targets) != 1 || rep.Targets[0].Name != targetName || !near(rep.Targets[0].Runtime.D(), videoSecs*time.Second, 500*time.Millisecond) {
		t.Errorf("targets = %+v, want %s with runtime ~%ds", rep.Targets, targetName, videoSecs)
	}
	if rep.Started.IsZero() || rep.Finished.Before(rep.Started) || rep.Tool == "" {
		t.Errorf("header: tool %q, started %v, finished %v", rep.Tool, rep.Started, rep.Finished)
	}

	iters := s.cfg.Profile.Iterations
	for _, l := range rep.Layers {
		for _, p := range rep.Probes {
			got := cellSamples(rep, l, p)
			if len(got) != iters {
				t.Errorf("%s %s: %d samples, want %d", l, p, len(got), iters)
				continue
			}
			for i, smp := range got {
				if smp.Error != "" || smp.Latency <= 0 || smp.Iteration != i+1 || smp.Target != targetName {
					t.Errorf("%s %s sample %d: %+v", l, p, i, smp)
				}
			}
		}
	}
	if n := len(rep.Samples); n != len(rep.Layers)*len(rep.Probes)*iters {
		t.Errorf("%d samples in total, want %d", n, len(rep.Layers)*len(rep.Probes)*iters)
	}
	if off := cellSamples(rep, config.LayerRclone, wantProbes[2])[0].Offset.D(); !near(off, 5*time.Second, 250*time.Millisecond) {
		t.Errorf("50%% seek offset = %v, want ~5s", off)
	}
	if off := cellSamples(rep, config.LayerRclone, wantProbes[4])[0].Offset.D(); off != 4*time.Second {
		t.Errorf("4s seek offset = %v, want 4s", off)
	}

	cells := len(rep.Layers) * len(rep.Probes)
	forgets := s.forgetCalls()
	if want := cells * (s.cfg.Profile.Warmup + iters); len(forgets) != want {
		t.Errorf("vfs/forget called %d times, want %d (once per run, warmups included)", len(forgets), want)
	}
	for _, f := range forgets {
		if f != videoPath {
			t.Errorf("vfs/forget file = %q, want %q", f, videoPath)
		}
	}
	for _, id := range s.bodyCalls() {
		if !strings.HasPrefix(id, "seg") {
			t.Errorf("fetched %q, want only articles of the video file", id)
		}
	}
	if n := s.authChallenges(); n != 0 {
		t.Errorf("infinidysk answered %d requests with a 401; credentials should be sent up front", n)
	}
	if lines := strings.Count(progress.String(), "\n"); lines != cells {
		t.Errorf("progress printed %d lines, want one per cell (%d):\n%s", lines, cells, progress.String())
	}
}

func TestRunRecordsLayerFailuresAsSampleErrors(t *testing.T) {
	s := newFakeStack(t)
	const badKey = "not-the-key-9c1e"
	s.cfg.Jellyfin.APIKey = badKey
	s.cfg.Profile.Layers = []config.Layer{config.LayerJellyfin, config.LayerRclone}
	s.cfg.Profile.ColdCache = false
	s.cfg.Profile.SeekPoints, _ = config.ParseSeekPoints("50%,30s") // 30s is past the end

	rep, err := profiler.Run(t.Context(), profiler.Options{Config: s.cfg, Mode: profiler.ModeAll})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := rep.Targets[0].Runtime.D(); !near(got, videoSecs*time.Second, 500*time.Millisecond) {
		t.Errorf("runtime = %v, want ~%ds probed through the working layer", got, videoSecs)
	}
	for _, smp := range rep.Samples {
		switch smp.Layer {
		case config.LayerJellyfin:
			if smp.Error == "" || smp.Latency != 0 {
				t.Errorf("jellyfin with a wrong api_key: %+v, want an error", smp)
			}
			if strings.Contains(smp.Error, badKey) {
				t.Errorf("sample error leaks the api key: %q", smp.Error)
			}
		case config.LayerRclone:
			if pastEnd := smp.Point == "30s"; (smp.Error != "") != pastEnd {
				t.Errorf("rclone %s: error %q, want one only past the end of the video", smp.Probe, smp.Error)
			}
		}
	}
	if len(rep.Samples) != 2*3*s.cfg.Profile.Iterations {
		t.Errorf("%d samples, want %d", len(rep.Samples), 2*3*s.cfg.Profile.Iterations)
	}
	if n := len(s.forgetCalls()); n != 0 {
		t.Errorf("vfs/forget called %d times without cold_cache", n)
	}
}

func TestRunUsenetOnlyMapsPercentSeeksToSegments(t *testing.T) {
	s := newFakeStack(t)
	s.cfg.Profile.Layers = []config.Layer{config.LayerUsenet}
	s.cfg.Profile.ColdCache = false
	s.cfg.Profile.Warmup = 0
	s.cfg.Profile.Iterations = 1
	s.cfg.Profile.SeekPoints, _ = config.ParseSeekPoints("50%,4s")
	s.cfg.Tools.FFmpeg = "/nonexistent/ffmpeg" // not needed without an ffmpeg layer

	rep, err := profiler.Run(t.Context(), profiler.Options{Config: s.cfg, Mode: profiler.ModeAll})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Targets[0].Runtime != 0 {
		t.Errorf("runtime = %v, want unknown", rep.Targets[0].Runtime.D())
	}
	byPoint := map[string]result.Sample{}
	for _, smp := range rep.Samples {
		byPoint[smp.Probe.String()] = smp
	}
	for _, p := range []string{"startup", "seek 50%"} {
		if smp := byPoint[p]; smp.Error != "" || smp.Latency <= 0 {
			t.Errorf("%s: %+v, want a latency", p, smp)
		}
	}
	if smp := byPoint["seek 4s"]; !strings.Contains(smp.Error, "runtime unknown") {
		t.Errorf("seek 4s without a runtime: error %q, want it to say the runtime is unknown", smp.Error)
	}
	// Startup reads the first segment; 50% of 10 segments is round(4.5) = index 5.
	if got, want := s.bodyCalls(), []string{segmentID(1), segmentID(6)}; !slices.Equal(got, want) {
		t.Errorf("fetched %v, want %v", got, want)
	}
}

func TestRunStopsPromptlyOnCancel(t *testing.T) {
	s := newFakeStack(t)
	s.cfg.Profile.Layers = []config.Layer{config.LayerRclone}
	s.cfg.Profile.Warmup = 0
	s.cfg.Profile.Iterations = 1
	s.cfg.Profile.Cooldown = config.Duration(time.Hour)
	s.cfg.Profile.SeekPoints, _ = config.ParseSeekPoints("4s")

	// Cancel as soon as the first cell finishes; the run then sits in an
	// hour-long cooldown, which must not hold it up.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := time.Now()
	rep, err := profiler.Run(ctx, profiler.Options{
		Config: s.cfg, Mode: profiler.ModeAll,
		Progress: writerFunc(func(p []byte) (int, error) { cancel(); return len(p), nil }),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("Run took %v after cancel", took)
	}
	if rep == nil || rep.Finished.IsZero() || len(rep.Targets) != 1 {
		t.Fatalf("partial report = %+v, want targets and Finished set", rep)
	}
	if len(rep.Samples) != 1 || rep.Samples[0].Probe.Kind != result.Startup || rep.Samples[0].Error != "" {
		t.Errorf("samples = %+v, want just the finished startup run", rep.Samples)
	}
}

func TestRunFailsEarlyWhenItCannotMeasure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		break_ func(*config.Config)
		want   string
	}{
		{"ffmpeg missing", func(c *config.Config) { c.Tools.FFmpeg = "/nonexistent/ffmpeg" }, "tools.ffmpeg"},
		{"rc unreachable", func(c *config.Config) { c.Rclone.RCURL = "http://127.0.0.1:1" }, "rclone rc"},
		{"rc rejects credentials", func(c *config.Config) { c.Rclone.RCPassword = "nope" }, "rclone rc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newFakeStack(t)
			tc.break_(s.cfg)
			rep, err := profiler.Run(t.Context(), profiler.Options{Config: s.cfg, Mode: profiler.ModeAll})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one mentioning %q", err, tc.want)
			}
			if rep != nil {
				t.Errorf("report = %+v, want none", rep)
			}
			if n := len(s.bodyCalls()) + len(s.forgetCalls()); n != 0 {
				t.Errorf("%d requests reached the stack before failing", n)
			}
		})
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
