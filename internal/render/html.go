package render

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/result"
)

var (
	//go:embed html.tmpl
	htmlTmpl string
	//go:embed html.css
	htmlCSS string
	//go:embed html.js
	htmlJS string

	htmlPage = template.Must(template.New("page").Funcs(template.FuncMap{
		"inc":  func(i int) int { return i + 1 },
		"mod2": func(i int) bool { return i%2 == 1 },
	}).Parse(htmlTmpl))
)

// html writes a self-contained report page: inline CSS, SVG and script, no
// network requests, readable with scripts off.
func html(w io.Writer, r *result.Report, _ Options) error {
	return htmlPage.Execute(w, newPage(r))
}

// minPlotPx is the narrowest plot in a two-column desktop card. A value is
// printed inside a stacked segment only if it fits at this width, so the
// same labels show at every desktop width; phones hide them all.
const minPlotPx = 300

type pageView struct {
	CSS     template.CSS
	JS      template.JS
	Tool    string
	Date    string
	DateISO string
	Length  string
	Runs    string
	Cache   string
	Timeout string
	Samples int
	Slots   []string // every colour slot, for the hatch patterns
	Layers  []layerView
	Tiles   []tileView
	Ticks   []tickView
	Targets []targetView
	Errors  []errorView
}

// layerView carries a layer's colour slot: its position in config.AllLayers,
// so a layer keeps its colour whichever layers a run measured.
type layerView struct {
	Name string
	Slot string // "0".."3", or "x" for a layer this build doesn't know
}

type tileView struct {
	Label string
	Value string
	Note  string
	Layer *layerView // swatch beside the value
	Alert bool       // failures: status icon
}

type tickView struct {
	At    string // percent of the plot width
	Label string
}

type targetView struct {
	ID       string
	Name     string
	Runtime  string
	Probes   []probeView
	Splits   []splitView
	Notes    []string
	HasFails bool
	Negative bool // some hop is negative; explain the hatching
}

type probeView struct {
	Name  string
	Cells []cellView
}

type cellView struct {
	Layer  layerView
	OK     bool
	Bar    string   // p50, percent
	P95    string   // percent
	Dots   []string // each successful run, percent
	N      int
	Failed int
	Min    string // seconds, no unit: the table's caption names it
	P50    string
	P95s   string
	Max    string
	Tip    tipView
}

type splitView struct {
	Probe string
	Segs  []segView
	Gaps  []string  // boundaries between segments, percent
	Negs  []segView // hops faster than the layer below, hatched
	Top   string    // tick at the top layer's p50 when hops are negative
	Total string
	Empty string // why there is no bar
	Tip   tipView
}

type segView struct {
	Layer layerView
	X     string
	W     string
	Last  bool   // carries the rounded data end
	Label string // printed inside when it fits
	LX    string
	Tip   tipView
}

// tipView is one tooltip: the value leads, the label and detail follow.
type tipView struct {
	Value  string
	Label  string
	Detail string
}

func (t tipView) Text() string {
	return strings.TrimSpace(t.Label + ": " + t.Value + ". " + t.Detail)
}

type errorView struct {
	Message string
	Where   []string
}

func newPage(r *result.Report) pageView {
	s := r.Summarize()
	sc := newScale(r, s)
	p := pageView{
		CSS:     template.CSS(htmlCSS),
		JS:      template.JS(htmlJS),
		Tool:    r.Tool,
		Date:    r.Started.UTC().Format("2 Jan 2006, 15:04 UTC"),
		DateISO: r.Started.UTC().Format(time.RFC3339),
		Length:  fmtSpan(r.Finished.Sub(r.Started)),
		Runs:    fmt.Sprintf("%d per cell, after %d warmup", r.Settings.Iterations, r.Settings.Warmup),
		Cache:   map[bool]string{true: "cold", false: "warm"}[r.Settings.ColdCache],
		Timeout: fmtSpan(r.Settings.Timeout.D()),
		Samples: len(r.Samples),
		Ticks:   sc.ticks(),
		Slots:   []string{"0", "1", "2", "3", "x"},
	}
	for _, l := range r.Layers {
		p.Layers = append(p.Layers, layerOf(l))
	}
	runs := samplesByKey(r)
	for i, t := range r.Targets {
		tv := newTarget(r, s, sc, runs, t)
		tv.ID = "t" + strconv.Itoa(i+1)
		p.Targets = append(p.Targets, tv)
	}
	p.Tiles = tiles(r, s)
	p.Errors = errorsOf(r)
	return p
}

func layerOf(l config.Layer) layerView {
	if i := slices.Index(config.AllLayers, l); i >= 0 {
		return layerView{string(l), strconv.Itoa(i)}
	}
	return layerView{string(l), "x"}
}

func newTarget(r *result.Report, s result.Summary, sc scale, runs map[result.Key][]result.Millis, t result.Target) targetView {
	tv := targetView{Name: t.Name}
	if t.Runtime > 0 {
		tv.Runtime = fmtSpan(t.Runtime.D()) + " runtime"
	}
	for _, pr := range r.Probes {
		pv := probeView{Name: pr.String()}
		for _, l := range r.Layers {
			st, ok := s[result.Key{Target: t.Name, Probe: pr, Layer: l}]
			if !ok {
				continue
			}
			c := cellView{Layer: layerOf(l), OK: st.OK(), N: st.N, Failed: st.Failed,
				Min: "–", P50: "–", P95s: "–", Max: "–"}
			c.Tip.Label = fmt.Sprintf("%s, %s", l, pr)
			if c.OK {
				c.Bar, c.P95 = sc.pct(st.P50), sc.pct(st.P95)
				c.Min, c.P50, c.P95s, c.Max = fmtNum(st.Min), fmtNum(st.P50), fmtNum(st.P95), fmtNum(st.Max)
				var vals []string
				for _, v := range runs[result.Key{Target: t.Name, Probe: pr, Layer: l}] {
					c.Dots = append(c.Dots, sc.pct(v))
					vals = append(vals, fmtNum(v))
				}
				c.Tip.Value = "p50 " + fmtSec(st.P50)
				c.Tip.Detail = fmt.Sprintf("p95 %s. Runs: %s s.", fmtSec(st.P95), strings.Join(vals, ", "))
			} else {
				c.Tip.Value = "no successful run"
			}
			if st.Failed > 0 {
				c.Tip.Detail += fmt.Sprintf(" %d of %d failed.", st.Failed, st.N+st.Failed)
				tv.HasFails = true
			}
			pv.Cells = append(pv.Cells, c)
		}
		if len(pv.Cells) > 0 {
			tv.Probes = append(tv.Probes, pv)
		}
		sp := newSplit(r, s, sc, t.Name, pr)
		tv.Negative = tv.Negative || len(sp.Negs) > 0
		tv.Splits = append(tv.Splits, sp)
		tv.Notes = append(tv.Notes, missingNotes(r, s, t.Name, pr)...)
	}
	return tv
}

// samplesByKey lists each cell's successful latencies in run order.
func samplesByKey(r *result.Report) map[result.Key][]result.Millis {
	out := map[result.Key][]result.Millis{}
	for _, sm := range r.Samples {
		if sm.Error == "" {
			k := result.Key{Target: sm.Target, Probe: sm.Probe, Layer: sm.Layer}
			out[k] = append(out[k], sm.Latency)
		}
	}
	return out
}

// newSplit lays the attribution out as one stacked bar, bottom layer first.
// Positive hops stack; a negative hop cannot, so it is drawn hatched over the
// end of the bar it takes back, and a tick marks the top layer's real p50.
func newSplit(r *result.Report, s result.Summary, sc scale, target string, pr result.Probe) splitView {
	sp := splitView{Probe: pr.String()}
	hops := r.Attribution(s, target, pr)
	if hops == nil {
		sp.Empty = "fewer than two layers succeeded"
		return sp
	}
	top := hops[len(hops)-1]
	sp.Total = fmtSec(top.Total)
	sp.Tip = tipView{Value: sp.Total, Label: fmt.Sprintf("%s p50 at %s", pr, top.Layer)}
	var parts []string
	var negW []float64
	var x float64
	for i, h := range hops {
		lv := layerOf(h.Layer)
		tip := tipView{Value: fmtSigned(h.Added), Label: fmt.Sprintf("%s adds, %s", h.Layer, pr),
			Detail: fmt.Sprintf("%s p50 %s", h.Layer, fmtSec(h.Total))}
		if i == 0 {
			tip = tipView{Value: fmtSec(h.Added), Label: fmt.Sprintf("%s, the floor, %s", h.Layer, pr)}
			parts = append(parts, fmt.Sprintf("%s %s", h.Layer, fmtNum(h.Added)))
		} else {
			tip.Detail += fmt.Sprintf(" vs %s below", fmtSec(hops[i-1].Total))
			parts = append(parts, fmt.Sprintf("%s %s", h.Layer, fmtSignedNum(h.Added)))
		}
		if h.Added < 0 {
			negW = append(negW, sc.frac(-h.Added))
			sp.Negs = append(sp.Negs, segView{Layer: lv, W: pctStr(negW[len(negW)-1]), Tip: tip})
			continue
		}
		w := sc.frac(h.Added)
		seg := segView{Layer: lv, X: pctStr(x), W: pctStr(w), Tip: tip}
		if label := fmtNum(h.Added); w*minPlotPx >= labelPx(label) {
			seg.Label, seg.LX = label, pctStr(x+w/2)
		}
		if x > 0 {
			sp.Gaps = append(sp.Gaps, pctStr(x))
		}
		sp.Segs = append(sp.Segs, seg)
		x += w
	}
	if n := len(sp.Segs); n > 0 {
		sp.Segs[n-1].Last = true
	}
	// Negative hops hatch back from the gross end, latest hop rightmost.
	for i := len(sp.Negs) - 1; i >= 0; i-- {
		x -= negW[i]
		sp.Negs[i].X = pctStr(x)
	}
	if len(sp.Negs) > 0 {
		sp.Top = sc.pct(top.Total)
	}
	sp.Tip.Detail = strings.Join(parts, ", ") + " s"
	return sp
}

// missingNotes explains a split that skipped a layer with no successful run:
// the next measured layer up absorbs its time, or the bar stops short.
func missingNotes(r *result.Report, s result.Summary, target string, pr result.Probe) []string {
	if r.Attribution(s, target, pr) == nil {
		return nil
	}
	ok := func(l config.Layer) bool { return s[result.Key{Target: target, Probe: pr, Layer: l}].OK() }
	var out []string
	for i, l := range r.Layers {
		if _, measured := s[result.Key{Target: target, Probe: pr, Layer: l}]; !measured || ok(l) {
			continue
		}
		note := fmt.Sprintf("%s: %s had no successful run, so the bar stops below it.", pr, l)
		for _, up := range slices.Backward(r.Layers[:i]) {
			if ok(up) {
				note = fmt.Sprintf("%s: %s had no successful run, so the %s segment includes its time.", pr, l, up)
				break
			}
		}
		out = append(out, note)
	}
	return out
}

func tiles(r *result.Report, s result.Summary) []tileView {
	var out []tileView
	top := r.Layers[0]
	type pick struct {
		st     result.Stats
		target string
	}
	var start, seek *pick
	added := map[config.Layer][]result.Millis{}
	probes := 0
	for _, t := range r.Targets {
		for _, pr := range r.Probes {
			if st, ok := s[result.Key{Target: t.Name, Probe: pr, Layer: top}]; ok && st.OK() {
				slot := &seek
				if pr.Kind == result.Startup {
					slot = &start
				}
				if *slot == nil || st.P50 > (*slot).st.P50 {
					*slot = &pick{st, t.Name}
				}
			}
			if hops := r.Attribution(s, t.Name, pr); hops != nil {
				probes++
				for _, h := range hops {
					added[h.Layer] = append(added[h.Layer], h.Added)
				}
			}
		}
	}
	if start != nil {
		note := start.target
		if len(r.Targets) > 1 {
			note += fmt.Sprintf(", slowest of %d targets", len(r.Targets))
		}
		out = append(out, tileView{Label: fmt.Sprintf("Startup p50 through %s", top), Value: fmtSec(start.st.P50), Note: note})
	}
	if seek != nil {
		out = append(out, tileView{Label: fmt.Sprintf("Slowest seek p50 through %s", top), Value: fmtSec(seek.st.P50),
			Note: fmt.Sprintf("%s, %s", seek.st.Probe, seek.target)})
	}
	var most config.Layer
	var mostMed result.Millis
	for _, l := range r.Layers {
		if v, ok := added[l]; ok {
			if m := median(v); most == "" || m > mostMed {
				most, mostMed = l, m
			}
		}
	}
	if most != "" {
		lv := layerOf(most)
		out = append(out, tileView{Label: "Layer adding the most", Value: string(most), Layer: &lv,
			Note: fmt.Sprintf("%s median at p50 over %d probes", fmtSigned(mostMed), probes)})
	}
	failed, dead := 0, 0
	for _, st := range r.Ordered(s) {
		failed += st.Failed
		if !st.OK() {
			dead++
		}
	}
	note := fmt.Sprintf("of %d runs", len(r.Samples))
	if dead > 0 {
		note += fmt.Sprintf(", %d %s never succeeded", dead, plural(dead, "cell", "cells"))
	}
	out = append(out, tileView{Label: "Failed runs", Value: strconv.Itoa(failed), Note: note, Alert: failed > 0})
	return out
}

func median(v []result.Millis) result.Millis {
	v = slices.Clone(v)
	slices.Sort(v)
	n := len(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

// errorsOf groups failed samples by message, then by cell, in report order.
func errorsOf(r *result.Report) []errorView {
	type cell struct {
		msg string
		key result.Key
	}
	var msgs []string
	var cells []cell
	count := map[cell]int{}
	for _, sm := range r.Samples {
		if sm.Error == "" {
			continue
		}
		c := cell{sm.Error, result.Key{Target: sm.Target, Probe: sm.Probe, Layer: sm.Layer}}
		if !slices.Contains(msgs, sm.Error) {
			msgs = append(msgs, sm.Error)
		}
		if count[c] == 0 {
			cells = append(cells, c)
		}
		count[c]++
	}
	var out []errorView
	for _, m := range msgs {
		ev := errorView{Message: m}
		for _, c := range cells {
			if c.msg == m {
				ev.Where = append(ev.Where, fmt.Sprintf("%d %s: %s, %s, %s", count[c], plural(count[c], "run", "runs"),
					c.key.Target, c.key.Probe, c.key.Layer))
			}
		}
		out = append(out, ev)
	}
	return out
}

// scale maps seconds onto one shared axis, so every chart on the page
// compares directly.
type scale struct{ max, step float64 }

func newScale(r *result.Report, s result.Summary) scale {
	var hi float64
	for _, sm := range r.Samples {
		if sm.Error == "" {
			hi = max(hi, secs(sm.Latency))
		}
	}
	// A split's positive hops can stack past every sample when a hop is
	// negative, so the axis must reach their sum too.
	for _, t := range r.Targets {
		for _, p := range r.Probes {
			var gross float64
			for _, h := range r.Attribution(s, t.Name, p) {
				gross += max(secs(h.Added), 0)
			}
			hi = max(hi, gross)
		}
	}
	if hi <= 0 {
		return scale{1, 0.2}
	}
	raw := hi / 5
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step := 10 * mag
	for _, m := range []float64{1, 2, 2.5, 5} {
		if m*mag >= raw {
			step = m * mag
			break
		}
	}
	return scale{math.Ceil(hi/step-1e-9) * step, step}
}

func (sc scale) frac(m result.Millis) float64 { return min(1, max(0, secs(m)/sc.max)) }
func (sc scale) pct(m result.Millis) string   { return pctStr(sc.frac(m)) }

func (sc scale) ticks() []tickView {
	var out []tickView
	for i := 0; float64(i)*sc.step <= sc.max+1e-9; i++ {
		v := float64(i) * sc.step
		label := strconv.FormatFloat(math.Round(v*1e6)/1e6, 'f', -1, 64)
		out = append(out, tickView{At: pctStr(v / sc.max), Label: label + "\u00a0s"})
	}
	return out
}

func pctStr(f float64) string { return strconv.FormatFloat(f*100, 'f', 2, 64) + "%" }

// labelPx estimates the width a segment label needs at 12px, with padding.
func labelPx(s string) float64 { return float64(len(s))*7 + 12 }

func secs(m result.Millis) float64 { return m.D().Seconds() }

func fmtNum(m result.Millis) string { return strconv.FormatFloat(secs(m), 'f', 2, 64) }
func fmtSec(m result.Millis) string { return fmtNum(m) + "\u00a0s" }

func fmtSignedNum(m result.Millis) string {
	if m < 0 {
		return "\u2212" + fmtNum(-m)
	}
	return "+" + fmtNum(m)
}

func fmtSigned(m result.Millis) string { return fmtSignedNum(m) + "\u00a0s" }

// fmtSpan prints a wall-clock span the way a person says it: "8 min 45 s".
func fmtSpan(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	var parts []string
	if h > 0 {
		parts = append(parts, fmt.Sprintf("%d\u00a0h", h))
	}
	if m > 0 {
		parts = append(parts, fmt.Sprintf("%d\u00a0min", m))
	}
	if s > 0 && h == 0 || len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%d\u00a0s", s))
	}
	return strings.Join(parts, " ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
