package render

import (
	"errors"
	"io"

	"github.com/jackellisw/nzbfirstframe/internal/result"
)

func html(w io.Writer, r *result.Report, _ Options) error {
	return errors.New("html renderer not implemented")
}
