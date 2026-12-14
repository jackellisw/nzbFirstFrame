package render

import (
	"encoding/csv"
	"io"
	"strconv"

	"github.com/jackellisw/nzbfirstframe/internal/result"
)

// csvSamples writes one row per measured sample.
func csvSamples(w io.Writer, r *result.Report, _ Options) error {
	cw := csv.NewWriter(w)
	cw.Write([]string{"target", "layer", "kind", "point", "offset_ms", "iteration", "latency_ms", "error"})
	ms := func(m result.Millis) string { return strconv.FormatFloat(float64(m)/1e6, 'f', 3, 64) }
	for _, s := range r.Samples {
		cw.Write([]string{s.Target, string(s.Layer), string(s.Kind), s.Point, ms(s.Offset), strconv.Itoa(s.Iteration), ms(s.Latency), s.Error})
	}
	cw.Flush()
	return cw.Error()
}
