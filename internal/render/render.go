// Package render turns a result.Report into each output format.
package render

import (
	"fmt"
	"io"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/result"
)

// Options describe the destination. Only the terminal format reads them.
type Options struct {
	Color bool // emit ANSI colour
	Width int  // columns available; 0 means 80
}

type renderer func(w io.Writer, r *result.Report, o Options) error

var renderers = map[config.OutputFormat]renderer{
	config.FormatTerminal: terminal,
	config.FormatHTML:     html,
	config.FormatJSON:     func(w io.Writer, r *result.Report, _ Options) error { return r.Write(w) },
	config.FormatCSV:      csvSamples,
}

// Render writes r to w in the given format.
func Render(w io.Writer, f config.OutputFormat, r *result.Report, o Options) error {
	render, ok := renderers[f]
	if !ok {
		return fmt.Errorf("unknown output format %q", f)
	}
	return render(w, r, o)
}
