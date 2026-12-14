// Package result is the data model shared by the profiler, which produces a
// Report, and the renderers, which turn one into a table, chart or file.
package result

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
)

// Kind is what a probe measures.
type Kind string

const (
	Startup Kind = "startup" // first frame from the start of the media
	Seek    Kind = "seek"    // first frame after opening at a seek point
)

// Probe is one position measured on every target and layer.
type Probe struct {
	Kind  Kind   `json:"kind"`
	Point string `json:"point,omitempty"` // seek point as configured, e.g. "50%"; empty for startup
}

func (p Probe) String() string {
	if p.Kind == Startup {
		return "startup"
	}
	return "seek " + p.Point
}

// Millis is a duration that reads and writes as fractional milliseconds,
// rounded to the microsecond.
type Millis time.Duration

func (m Millis) D() time.Duration { return time.Duration(m) }

func (m Millis) MarshalJSON() ([]byte, error) {
	return json.Marshal(math.Round(float64(m)/1e3) / 1e3)
}

func (m *Millis) UnmarshalJSON(b []byte) error {
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	*m = Millis(math.Round(f * 1e6))
	return nil
}

// Sample is one measured run. Warmup runs are never recorded.
type Sample struct {
	Target string       `json:"target"`
	Layer  config.Layer `json:"layer"`
	Probe
	Offset    Millis `json:"offset_ms"`  // resolved position in the media
	Iteration int    `json:"iteration"`  // 1-based
	Latency   Millis `json:"latency_ms"` // time to first frame; zero when Error is set
	Error     string `json:"error,omitempty"`
}

// Target describes a profiled media item.
type Target struct {
	Name    string `json:"name"`
	Runtime Millis `json:"runtime_ms,omitempty"` // zero when it couldn't be probed
}

// Settings records how the run was measured.
type Settings struct {
	Iterations int    `json:"iterations"`
	Warmup     int    `json:"warmup"`
	Timeout    Millis `json:"timeout_ms"`
	Cooldown   Millis `json:"cooldown_ms"`
	ColdCache  bool   `json:"cold_cache"`
}

// Report is a complete profiling run. Layers, Probes and Targets carry the
// display order; Samples carry the measurements.
type Report struct {
	Tool     string         `json:"tool"`
	Started  time.Time      `json:"started"`
	Finished time.Time      `json:"finished"`
	Settings Settings       `json:"settings"`
	Layers   []config.Layer `json:"layers"` // stack order, top first
	Probes   []Probe        `json:"probes"`
	Targets  []Target       `json:"targets"`
	Samples  []Sample       `json:"samples"`
}

// Key identifies one cell of the summary.
type Key struct {
	Target string
	Probe  Probe
	Layer  config.Layer
}

// Stats summarizes the samples of one Key.
type Stats struct {
	Target string       `json:"target"`
	Layer  config.Layer `json:"layer"`
	Probe
	N      int      `json:"n"`      // successful samples
	Failed int      `json:"failed"` // samples with an error
	Min    Millis   `json:"min_ms"`
	P50    Millis   `json:"p50_ms"`
	P95    Millis   `json:"p95_ms"`
	Max    Millis   `json:"max_ms"`
	Mean   Millis   `json:"mean_ms"`
	Errors []string `json:"errors,omitempty"` // distinct messages, first few
}

// OK reports whether at least one sample succeeded.
func (s Stats) OK() bool { return s.N > 0 }

// Summary maps each measured cell to its stats.
type Summary map[Key]Stats

// Summarize groups samples by target, probe and layer.
func (r *Report) Summarize() Summary {
	type acc struct {
		ok   []time.Duration
		errs []string
	}
	groups := map[Key]*acc{}
	for _, s := range r.Samples {
		k := Key{s.Target, s.Probe, s.Layer}
		a := groups[k]
		if a == nil {
			a = &acc{}
			groups[k] = a
		}
		if s.Error != "" {
			a.errs = append(a.errs, s.Error)
		} else {
			a.ok = append(a.ok, s.Latency.D())
		}
	}
	out := make(Summary, len(groups))
	for k, a := range groups {
		st := Stats{Target: k.Target, Layer: k.Layer, Probe: k.Probe, N: len(a.ok), Failed: len(a.errs)}
		for _, e := range a.errs {
			if len(st.Errors) < 3 && !slices.Contains(st.Errors, e) {
				st.Errors = append(st.Errors, e)
			}
		}
		if len(a.ok) > 0 {
			slices.Sort(a.ok)
			var sum time.Duration
			for _, d := range a.ok {
				sum += d
			}
			st.Min = Millis(a.ok[0])
			st.Max = Millis(a.ok[len(a.ok)-1])
			st.P50 = Millis(percentile(a.ok, 0.50))
			st.P95 = Millis(percentile(a.ok, 0.95))
			st.Mean = Millis(sum / time.Duration(len(a.ok)))
		}
		out[k] = st
	}
	return out
}

// Ordered returns the stats in display order: target, then probe, then layer.
func (r *Report) Ordered(s Summary) []Stats {
	var out []Stats
	for _, t := range r.Targets {
		for _, p := range r.Probes {
			for _, l := range r.Layers {
				if st, ok := s[Key{t.Name, p, l}]; ok {
					out = append(out, st)
				}
			}
		}
	}
	return out
}

// percentile interpolates linearly between closest ranks of sorted xs.
func percentile(xs []time.Duration, q float64) time.Duration {
	pos := q * float64(len(xs)-1)
	lo := int(pos)
	if lo+1 >= len(xs) {
		return xs[len(xs)-1]
	}
	frac := pos - float64(lo)
	return xs[lo] + time.Duration(math.Round(frac*float64(xs[lo+1]-xs[lo])))
}

// Hop is the latency one layer adds on top of the layer beneath it.
type Hop struct {
	Layer config.Layer
	Total Millis // the layer's own p50
	Added Millis // Total minus the p50 of the next measured layer below; may be negative
}

// Attribution splits the p50 of the top measured layer into what each layer
// adds, bottom of the stack first. Layers without a successful sample are
// skipped. It returns nil when fewer than two layers succeeded, since there
// is nothing to attribute.
func (r *Report) Attribution(s Summary, target string, p Probe) []Hop {
	var hops []Hop
	var below Millis
	for _, l := range slices.Backward(r.Layers) {
		st, ok := s[Key{target, p, l}]
		if !ok || !st.OK() {
			continue
		}
		hops = append(hops, Hop{Layer: l, Total: st.P50, Added: st.P50 - below})
		below = st.P50
	}
	if len(hops) < 2 {
		return nil
	}
	return hops
}

// Write encodes the report as indented JSON, with its summary alongside the
// raw samples for scripts that only want the numbers.
func (r *Report) Write(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		*Report
		Summary []Stats `json:"summary"`
	}{r, r.Ordered(r.Summarize())})
}

// Read decodes a report written by Write. The summary is ignored and
// recomputed from the samples.
func Read(rd io.Reader) (*Report, error) {
	var r Report
	if err := json.NewDecoder(rd).Decode(&r); err != nil {
		return nil, fmt.Errorf("decoding report: %w", err)
	}
	if len(r.Layers) == 0 || len(r.Targets) == 0 {
		return nil, fmt.Errorf("not an nzbff report (no layers or targets)")
	}
	return &r, nil
}
