package render

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/result"
)

var update = flag.Bool("update", false, "rewrite golden files")

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func loadSample(t *testing.T) *result.Report {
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

func renderTerminal(t *testing.T, r *result.Report, o Options) string {
	t.Helper()
	var b bytes.Buffer
	if err := Render(&b, config.FormatTerminal, r, o); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestTerminalGolden(t *testing.T) {
	r := loadSample(t)
	for _, w := range []int{60, 80, 120} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			got := renderTerminal(t, r, Options{Width: w})
			path := filepath.Join("testdata", fmt.Sprintf("terminal-%d.golden", w))
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create)", err)
			}
			if got != string(want) {
				t.Errorf("output differs from %s (run with -update to accept):\n%s", path, got)
			}
		})
	}
}

func TestTerminalFitsWidth(t *testing.T) {
	long := loadSample(t)
	long.Tool = strings.Repeat("nzbff ", 20)
	name := strings.Repeat("a-very-long-release-name.", 8)
	for i := range long.Samples {
		s := &long.Samples[i]
		if s.Target == long.Targets[1].Name {
			s.Target = name
			if s.Error != "" {
				s.Error = strings.Repeat("connection reset by peer; ", 10)
			}
		}
	}
	long.Targets[1].Name = name
	for _, r := range []*result.Report{loadSample(t), long} {
		testFitsWidth(t, r)
	}
}

func testFitsWidth(t *testing.T, r *result.Report) {
	t.Helper()
	for _, w := range []int{0, 1, 20, 49, 50, 60, 72, 80, 100, 120, 200} {
		for _, color := range []bool{false, true} {
			out := renderTerminal(t, r, Options{Width: w, Color: color})
			limit := w
			if w == 0 {
				limit = 80
			}
			// Below 50 columns the layout keeps its 50-column minimum and
			// the terminal wraps; it must still render without panicking.
			limit = min(max(limit, 50), 110)
			for i, line := range strings.Split(out, "\n") {
				if n := utf8.RuneCountInString(ansi.ReplaceAllString(line, "")); n > limit {
					t.Errorf("width %d color %v: line %d is %d columns, over %d: %q", w, color, i+1, n, limit, line)
				}
			}
			if !color && strings.Contains(out, "\x1b") {
				t.Errorf("width %d: escape code in output with Color=false", w)
			}
			if color && !strings.Contains(out, "\x1b[") {
				t.Errorf("width %d: no colour with Color=true", w)
			}
		}
	}
}

// A layer faster than the one beneath it shows as a negative hop in the
// legend, and a single measured layer has no breakdown at all.
func TestTerminalAttribution(t *testing.T) {
	sample := func(l config.Layer, ms int) result.Sample {
		return result.Sample{Target: "film", Layer: l, Probe: result.Probe{Kind: result.Startup}, Iteration: 1, Latency: result.Millis(time.Duration(ms) * time.Millisecond)}
	}
	r := &result.Report{
		Tool:    "nzbff test",
		Layers:  []config.Layer{config.LayerJellyfin, config.LayerRclone, config.LayerInfinidysk},
		Probes:  []result.Probe{{Kind: result.Startup}},
		Targets: []result.Target{{Name: "film"}},
		Samples: []result.Sample{
			sample(config.LayerJellyfin, 1500),
			sample(config.LayerRclone, 700),
			sample(config.LayerInfinidysk, 900),
		},
	}
	out := renderTerminal(t, r, Options{Width: 80})
	want := "infinidysk 900ms · rclone −200ms · jellyfin +800ms"
	if !strings.Contains(out, want) {
		t.Errorf("legend %q missing from:\n%s", want, out)
	}

	r.Samples = r.Samples[:1]
	if out := renderTerminal(t, r, Options{Width: 80}); strings.Contains(out, "where the time goes") {
		t.Errorf("breakdown shown for a single layer:\n%s", out)
	}
}

func TestDur(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{800 * time.Microsecond, "0.8ms"},
		{842 * time.Millisecond, "842ms"},
		{999700 * time.Microsecond, "1.00s"},
		{2410 * time.Millisecond, "2.41s"},
		{12400 * time.Millisecond, "12.4s"},
		{62 * time.Second, "1m02s"},
		{166 * time.Minute, "2h46m"},
		{-887 * time.Millisecond, "−887ms"},
	} {
		if got := dur(c.d); got != c.want {
			t.Errorf("dur(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
