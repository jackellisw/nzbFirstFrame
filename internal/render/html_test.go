package render

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/result"
)

func loadFixture(t *testing.T) *result.Report {
	t.Helper()
	f, err := os.Open("testdata/sample.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := result.Read(f)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func renderHTML(t *testing.T, r *result.Report) string {
	t.Helper()
	var b bytes.Buffer
	if err := Render(&b, config.FormatHTML, r, Options{}); err != nil {
		t.Fatalf("render: %v", err)
	}
	return b.String()
}

func TestHTMLShowsEveryLayerAndTarget(t *testing.T) {
	out := renderHTML(t, loadFixture(t))
	if !strings.HasPrefix(out, "<!DOCTYPE html>") {
		t.Errorf("output does not start with a doctype: %.40q", out)
	}
	for _, want := range []string{"jellyfin", "rclone", "infinidysk", "usenet", "dune-part-two", "severance-s02e01"} {
		if !strings.Contains(out, want) {
			t.Errorf("output never mentions %q", want)
		}
	}
	// The fixture's severance seek 90% usenet cell failed every run.
	if !strings.Contains(out, "no successful run") {
		t.Error("fully failed cell is not called out")
	}
	if !strings.Contains(out, "nntp: 430 no such article") {
		t.Error("distinct error message is missing")
	}
}

func TestHTMLLoadsNothingFromTheNetwork(t *testing.T) {
	out := renderHTML(t, loadFixture(t))
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(src|href|srcset|poster|action|data)\s*=\s*["']?\s*(https?:)?//`),
		regexp.MustCompile(`(?i)url\(\s*["']?\s*(https?:)?//`),
		regexp.MustCompile(`(?i)@import`),
		regexp.MustCompile(`(?i)<link\b`),
		regexp.MustCompile(`(?i)https?://`),
	} {
		if m := re.FindString(out); m != "" {
			t.Errorf("remote reference %q matches %s", m, re)
		}
	}
}

func TestHTMLEscapesNamesAndErrors(t *testing.T) {
	r := loadFixture(t)
	const name = `<script>alert(1)</script>`
	const msg = `<img src=x onerror=alert(2)>`
	old := r.Targets[0].Name
	r.Targets[0].Name = name
	for i := range r.Samples {
		if r.Samples[i].Target == old {
			r.Samples[i].Target = name
			if r.Samples[i].Error != "" {
				r.Samples[i].Error = msg
			}
		}
	}
	out := renderHTML(t, r)
	for _, raw := range []string{name, msg, "<img"} {
		if strings.Contains(out, raw) {
			t.Errorf("output contains unescaped %q", raw)
		}
	}
	if !strings.Contains(out, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("escaped target name is missing")
	}
}

// A layer faster than the one below it adds a negative hop, which the page
// must show as negative rather than hide or clamp.
func TestHTMLShowsNegativeHop(t *testing.T) {
	startup := result.Probe{Kind: result.Startup}
	r := &result.Report{
		Started:  time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC),
		Finished: time.Date(2026, 12, 14, 20, 1, 0, 0, time.UTC),
		Layers:   []config.Layer{config.LayerRclone, config.LayerInfinidysk},
		Probes:   []result.Probe{startup},
		Targets:  []result.Target{{Name: "film"}},
		Samples: []result.Sample{
			{Target: "film", Layer: config.LayerRclone, Probe: startup, Iteration: 1, Latency: result.Millis(time.Second)},
			{Target: "film", Layer: config.LayerInfinidysk, Probe: startup, Iteration: 1, Latency: result.Millis(1200 * time.Millisecond)},
		},
	}
	out := renderHTML(t, r)
	if !strings.Contains(out, "\u22120.20") {
		t.Error("rclone's hop of -0.20 s is not shown as negative")
	}
}

func TestHTMLRendersASingleLayer(t *testing.T) {
	startup := result.Probe{Kind: result.Startup}
	r := &result.Report{
		Layers:  []config.Layer{config.LayerUsenet},
		Probes:  []result.Probe{startup},
		Targets: []result.Target{{Name: "film"}},
		Samples: []result.Sample{
			{Target: "film", Layer: config.LayerUsenet, Probe: startup, Iteration: 1, Error: "timeout"},
		},
	}
	out := renderHTML(t, r)
	if !strings.Contains(out, "fewer than two layers succeeded") {
		t.Error("a split with nothing to attribute is not explained")
	}
}

// The reviewer's case: usenet 1 s, infinidysk 0.5 s, rclone 2 s. The positive
// hops stack to 2.5 s, past the slowest sample, and must stay on the axis.
func TestHTMLSplitStaysOnItsAxis(t *testing.T) {
	startup := result.Probe{Kind: result.Startup}
	at := func(l config.Layer, d time.Duration) result.Sample {
		return result.Sample{Target: "film", Layer: l, Probe: startup, Iteration: 1, Latency: result.Millis(d)}
	}
	r := &result.Report{
		Layers:  []config.Layer{config.LayerRclone, config.LayerInfinidysk, config.LayerUsenet},
		Probes:  []result.Probe{startup},
		Targets: []result.Target{{Name: "film"}},
		Samples: []result.Sample{
			at(config.LayerUsenet, time.Second),
			at(config.LayerInfinidysk, 500*time.Millisecond),
			at(config.LayerRclone, 2*time.Second),
		},
	}
	out := renderHTML(t, r)
	seg := regexp.MustCompile(`class="seg[^"]*" x="([0-9.]+)%" y="4" width="([0-9.]+)%"`)
	for _, m := range seg.FindAllStringSubmatch(out, -1) {
		var x, w float64
		fmt.Sscan(m[1], &x)
		fmt.Sscan(m[2], &w)
		if x+w > 100.01 {
			t.Errorf("segment ends at %.2f%% of the axis: %s", x+w, m[0])
		}
	}
}

func TestHTMLTickLabelsAreRound(t *testing.T) {
	for _, slowest := range []time.Duration{110 * time.Millisecond, 450 * time.Millisecond, 7300 * time.Millisecond} {
		startup := result.Probe{Kind: result.Startup}
		r := &result.Report{
			Layers:  []config.Layer{config.LayerRclone},
			Probes:  []result.Probe{startup},
			Targets: []result.Target{{Name: "film"}},
			Samples: []result.Sample{{Target: "film", Layer: config.LayerRclone, Probe: startup, Iteration: 1, Latency: result.Millis(slowest)}},
		}
		if noise := regexp.MustCompile(`\d\.\d{4,}\x{a0}s`).FindString(renderHTML(t, r)); noise != "" {
			t.Errorf("slowest %s: tick label %q", slowest, noise)
		}
	}
}
