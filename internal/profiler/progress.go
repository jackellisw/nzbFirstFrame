package profiler

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/result"
)

// progress reports status while the profile runs. Live mode keeps one line
// rewritten in place; otherwise each finished cell gets one line, so logs
// stay short. A nil writer prints nothing.
type progress struct {
	w     io.Writer
	live  bool
	width int // columns; the live line stays shorter so it never wraps
}

// status rewrites the live line; it is a no-op when not live.
func (p progress) status(parts ...string) {
	if p.w == nil || !p.live {
		return
	}
	line := []rune("  " + strings.Join(parts, " · "))
	if n := p.width - 1; len(line) > n {
		line = append(line[:max(n-1, 0)], '…')
	}
	fmt.Fprintf(p.w, "\r\x1b[K%s", string(line))
}

// done reports a finished cell from its recorded samples.
func (p progress) done(c cell, samples []result.Sample) {
	if p.w == nil || p.live {
		return
	}
	var st result.Stats
	for _, s := range (&result.Report{Samples: samples}).Summarize() {
		st = s
	}
	line := fmt.Sprintf("  %s", strings.Join(c.labels(), " · "))
	switch {
	case st.Failed == 0:
		line += fmt.Sprintf("  p50 %s", ms(st.P50.D()))
	case st.N > 0:
		line += fmt.Sprintf("  p50 %s, %d/%d failed: %s", ms(st.P50.D()), st.Failed, st.N+st.Failed, st.Errors[0])
	default:
		line += fmt.Sprintf("  failed: %s", st.Errors[0])
	}
	fmt.Fprintln(p.w, line)
}

// clear removes the live line.
func (p progress) clear() {
	if p.w != nil && p.live {
		fmt.Fprint(p.w, "\r\x1b[K")
	}
}

func ms(d time.Duration) string { return d.Round(time.Millisecond).String() }
