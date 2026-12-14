package render

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/result"
)

// The layout caps at maxContent columns on wide terminals so bars stay
// readable, and never shrinks below minContent, which leaves the bars about
// ten cells; narrower terminals wrap.
const (
	maxContent = 110
	minContent = 50
)

// SGR parameters. Only the 16 basic colours, so output follows the theme.
const (
	sgrBold    = "1"
	sgrDim     = "2"
	sgrRed     = "31"
	sgrYellow  = "33"
	sgrBlue    = "34"
	sgrMagenta = "35"
	sgrCyan    = "36"
)

var layerColor = map[config.Layer]string{
	config.LayerJellyfin:   sgrMagenta,
	config.LayerRclone:     sgrBlue,
	config.LayerInfinidysk: sgrCyan,
	config.LayerUsenet:     sgrYellow,
}

// eighths are the left-aligned partial blocks, index n is n/8 of a cell.
var eighths = []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}

const (
	solid = "█"
	faint = "░"
	alt   = "▒" // alternate segment fill in the stacked bar without colour
	cross = "✕"
	sep   = " · "
	gap   = "  "
)

// terminal draws the report as bar charts: one row per layer and probe, a
// stacked startup breakdown per target, all sized to o.Width.
func terminal(w io.Writer, r *result.Report, o Options) error {
	width := o.Width
	if width <= 0 {
		width = 80
	}
	t := &term{color: o.Color, width: max(min(width, maxContent), minContent)}
	s := r.Summarize()
	t.header(r)
	for _, tg := range r.Targets {
		t.target(r, s, tg)
	}
	t.footer()
	_, err := io.WriteString(w, t.b.String())
	return err
}

type term struct {
	b     strings.Builder
	color bool
	width int // content columns, margin included
}

// paint wraps s in an SGR sequence. Empty codes are ignored.
func (t *term) paint(s string, codes ...string) string {
	var cs []string
	for _, c := range codes {
		if c != "" {
			cs = append(cs, c)
		}
	}
	if !t.color || s == "" || len(cs) == 0 {
		return s
	}
	return "\x1b[" + strings.Join(cs, ";") + "m" + s + "\x1b[0m"
}

func (t *term) line(parts ...string) {
	t.b.WriteString(strings.Join(parts, ""))
	t.b.WriteByte('\n')
}

func (t *term) header(r *result.Report) {
	t.line()
	when := r.Started.Format("2 Jan 2006 15:04")
	if took := r.Finished.Sub(r.Started); took > 0 {
		when += sep + dur(took)
	}
	// The tool string carries build details after the version; the header
	// only needs "nzbff v0.1.0".
	tool, _, _ := strings.Cut(r.Tool, " (")
	tool = truncate(tool, t.width-2-len(gap)-cells(when))
	t.line("  ", t.paint(tool, sgrBold), strings.Repeat(" ", max(t.width-2-cells(tool)-cells(when), 0)), t.paint(when, sgrDim))
	t.line("  ", truncate("time to first frame and seek latency, per layer", t.width-2))

	st := r.Settings
	cache := "warm cache"
	if st.ColdCache {
		cache = "cold cache"
	}
	settings := strings.Join([]string{fmt.Sprintf("%d %s", st.Iterations, plural(st.Iterations, "run", "runs")), fmt.Sprintf("%d warmup", st.Warmup), cache}, sep)
	t.line("  ", t.paint(truncate(settings, t.width-2), sgrDim))
}

// row is one bar: a layer's stats for one probe.
type row struct {
	probe string // set on the first row of each probe only
	layer config.Layer
	st    result.Stats
}

func (rw row) note() string {
	if rw.st.Failed == 0 || !rw.st.OK() {
		return ""
	}
	return fmt.Sprintf("%d/%d failed", rw.st.Failed, rw.st.N+rw.st.Failed)
}

// layout holds one target's columns: indent, probe, layer, bar, p50, p95.
type layout struct {
	probeW, layerW, numW, barW int
	scale                      float64 // duration at the full bar width
}

const indent = "    "

func (t *term) target(r *result.Report, s result.Summary, tg result.Target) {
	var groups [][]row
	for _, p := range r.Probes {
		var g []row
		for _, l := range r.Layers {
			st, ok := s[result.Key{Target: tg.Name, Probe: p, Layer: l}]
			if !ok {
				continue
			}
			rw := row{layer: l, st: st}
			if len(g) == 0 {
				rw.probe = p.String()
			}
			g = append(g, rw)
		}
		if len(g) > 0 {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		return
	}

	lo := layout{numW: 3} // "p50"
	for _, g := range groups {
		for _, rw := range g {
			lo.probeW = max(lo.probeW, cells(rw.probe))
			lo.layerW = max(lo.layerW, cells(string(rw.layer)))
			if rw.st.OK() {
				lo.numW = max(lo.numW, cells(dur(rw.st.P50.D())), cells(dur(rw.st.P95.D())))
			}
		}
	}
	fixed := len(indent) + lo.probeW + len(gap) + lo.layerW + len(gap) + len(gap) + lo.numW + len(gap) + lo.numW
	lo.barW = max(t.width-fixed, 1)
	for _, g := range groups {
		for _, rw := range g {
			if !rw.st.OK() {
				continue
			}
			p95 := float64(rw.st.P95)
			lo.scale = max(lo.scale, p95)
			// Leave room for a failure note to the right of this row's bar.
			if n := rw.note(); n != "" {
				if room := lo.barW - len(gap) - cells(n); room > 0 {
					lo.scale = max(lo.scale, p95*float64(lo.barW)/float64(room))
				}
			}
		}
	}

	t.line()
	cols := pad("p50", lo.numW) + gap + pad("p95", lo.numW)
	runtime := ""
	if tg.Runtime > 0 {
		runtime = gap + dur(tg.Runtime.D())
	}
	name := truncate(tg.Name, t.width-2-cells(runtime)-len(gap)-cells(cols))
	fill := t.width - 2 - cells(name) - cells(runtime) - cells(cols)
	t.line("  ", t.paint(name, sgrBold), t.paint(runtime, sgrDim), strings.Repeat(" ", max(fill, 0)), t.paint(cols, sgrDim))

	for _, g := range groups {
		t.line()
		for _, rw := range g {
			t.barRow(lo, rw)
		}
	}
	for _, p := range r.Probes {
		if p.Kind == result.Startup {
			t.attribution(r.Attribution(s, tg.Name, p))
		}
	}
}

func (t *term) barRow(lo layout, rw row) {
	color := layerColor[rw.layer]
	lead := indent + padRight(rw.probe, lo.probeW) + gap
	label := t.paint(string(rw.layer), color) + strings.Repeat(" ", lo.layerW-cells(string(rw.layer))) + gap
	if !rw.st.OK() {
		msg := "failed"
		if len(rw.st.Errors) > 0 {
			msg = rw.st.Errors[0]
		}
		room := t.width - cells(lead) - lo.layerW - len(gap)
		t.line(lead, label, t.paint(truncate(cross+" "+msg, room), sgrRed))
		return
	}

	full, part, ext := bar(float64(rw.st.P50), float64(rw.st.P95), lo.scale, lo.barW)
	drawn := full + ext
	if part != "" {
		drawn++
	}
	used := drawn
	note := ""
	if n := rw.note(); n != "" && drawn+len(gap)+cells(n) <= lo.barW {
		note = gap + n
		used += cells(note)
	}
	t.line(lead, label,
		t.paint(strings.Repeat(solid, full)+part, color),
		t.paint(strings.Repeat(faint, ext), color),
		t.paint(note, sgrDim),
		strings.Repeat(" ", lo.barW-used), gap,
		pad(dur(rw.st.P50.D()), lo.numW), gap,
		t.paint(pad(dur(rw.st.P95.D()), lo.numW), sgrDim))
}

// bar returns the solid cells and partial glyph up to p50, and the number of
// faint cells from there to p95, on a scale where width cells = scale.
func bar(p50, p95, scale float64, width int) (full int, part string, ext int) {
	if scale <= 0 {
		return 0, "", 0
	}
	n8 := min(int(math.Round(p50/scale*float64(width)*8)), width*8)
	if n8 == 0 && p50 > 0 {
		n8 = 1
	}
	full, part = n8/8, eighths[n8%8]
	used := full
	if part != "" {
		used++
	}
	end := min(int(math.Round(p95/scale*float64(width))), width)
	return full, part, max(end-used, 0)
}

// attribution draws a stacked bar of what each layer adds to the top
// layer's p50, bottom of the stack first, with a legend beneath it.
func (t *term) attribution(hops []result.Hop) {
	if hops == nil {
		return
	}
	top := hops[len(hops)-1]
	width := t.width - len(indent)
	t.line()
	head := "where the time goes" + sep + "startup p50 "
	t.line(indent, t.paint(truncate(head, width-5), sgrDim), dur(top.Total.D()))
	var total float64
	for _, h := range hops {
		total += max(float64(h.Added), 0)
	}
	var b strings.Builder
	var cum float64
	edge, drawn := 0, 0
	for _, h := range hops {
		cum += max(float64(h.Added), 0)
		next := int(math.Round(cum / total * float64(width)))
		if next == edge {
			continue
		}
		fill := solid
		if !t.color && drawn%2 == 1 {
			fill = alt
		}
		b.WriteString(t.paint(strings.Repeat(fill, next-edge), layerColor[h.Layer]))
		edge = next
		drawn++
	}
	t.line(indent, b.String())

	// Legend, wrapped at item boundaries.
	var cur, plain string
	for i, h := range hops {
		v := dur(h.Added.D())
		if i > 0 && h.Added >= 0 {
			v = "+" + v
		}
		item := string(h.Layer) + " " + v
		styled := t.paint(string(h.Layer), layerColor[h.Layer]) + " " + v
		switch {
		case i == 0:
		case cells(plain)+cells(sep)+cells(item) > width:
			t.line(indent, cur)
			cur, plain = "", ""
		default:
			cur += t.paint(sep, sgrDim)
			plain += sep
		}
		cur += styled
		plain += item
	}
	t.line(indent, cur)
}

func (t *term) footer() {
	t.line()
	for _, f := range []string{
		"█ p50  ░ p95" + sep + "nzbff report <file> -format html for the full report",
		"█ p50  ░ p95" + sep + "-format html for the full report",
		"█ p50  ░ p95",
	} {
		if cells(f) <= t.width-2 {
			t.line("  ", t.paint(f, sgrDim))
			return
		}
	}
}

// dur formats a latency in at most five columns: 842ms, 2.41s, 12.4s, 1m02s.
func dur(d time.Duration) string {
	if d < 0 {
		return "−" + dur(-d)
	}
	ms := float64(d) / float64(time.Millisecond)
	sec := d.Seconds()
	switch {
	case ms < 9.95:
		return fmt.Sprintf("%.1fms", ms)
	case ms < 999.5:
		return fmt.Sprintf("%.0fms", ms)
	case sec < 9.995:
		return fmt.Sprintf("%.2fs", sec)
	case sec < 59.95:
		return fmt.Sprintf("%.1fs", sec)
	}
	if s := d.Round(time.Second); s < time.Hour {
		return fmt.Sprintf("%dm%02ds", s/time.Minute, s%time.Minute/time.Second)
	}
	m := d.Round(time.Minute)
	return fmt.Sprintf("%dh%02dm", m/time.Hour, m%time.Hour/time.Minute)
}

// cells is the display width of plain text. Every glyph used here is one
// column wide.
func cells(s string) int { return utf8.RuneCountInString(s) }

func truncate(s string, n int) string {
	if cells(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	return string([]rune(s)[:n-1]) + "…"
}

// pad right-aligns s in n columns.
func pad(s string, n int) string { return strings.Repeat(" ", max(n-cells(s), 0)) + s }

func padRight(s string, n int) string { return s + strings.Repeat(" ", max(n-cells(s), 0)) }
