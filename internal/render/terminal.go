package render

import (
	"errors"
	"io"

	"github.com/jackellisw/nzbfirstframe/internal/result"
)

func terminal(w io.Writer, r *result.Report, o Options) error {
	return errors.New("terminal renderer not implemented")
}
