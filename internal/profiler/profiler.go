// Package profiler runs first-frame and seek measurements across the stack.
package profiler

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"github.com/jackellisw/nzbfirstframe/internal/config"
	"github.com/jackellisw/nzbfirstframe/internal/result"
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
}

// Run executes the profile described by opts. Failed measurements are
// recorded as samples with an error; Run itself fails only when the run
// can't proceed at all (e.g. ffmpeg is missing, or ctx is cancelled).
func Run(ctx context.Context, opts Options) (*result.Report, error) {
	return nil, errors.New("profiling is not implemented yet")
}
