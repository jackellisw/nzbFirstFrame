package profiler

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/textproto"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
)

// nzbFile is the file within an NZB that the usenet layer fetches from: its
// article message IDs in segment order.
type nzbFile struct {
	Subject  string
	Segments []string
}

// segment returns the message ID at fraction f (0-1) of the file.
func (n nzbFile) segment(f float64) string {
	i := int(math.Round(max(0, min(1, f)) * float64(len(n.Segments)-1)))
	return n.Segments[i]
}

type xmlSegment struct {
	Bytes  int64  `xml:"bytes,attr"`
	Number int    `xml:"number,attr"`
	ID     string `xml:",chardata"`
}

// parseNZB returns the largest file in an NZB that isn't a .par2.
func parseNZB(r io.Reader) (nzbFile, error) {
	var doc struct {
		Files []struct {
			Subject  string       `xml:"subject,attr"`
			Segments []xmlSegment `xml:"segments>segment"`
		} `xml:"file"`
	}
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return nzbFile{}, fmt.Errorf("parsing nzb: %w", err)
	}
	var best nzbFile
	var bestBytes int64 = -1
	for _, f := range doc.Files {
		if strings.Contains(strings.ToLower(f.Subject), ".par2") || len(f.Segments) == 0 {
			continue
		}
		segs := slices.Clone(f.Segments)
		slices.SortFunc(segs, func(a, b xmlSegment) int { return cmp.Compare(a.Number, b.Number) })
		var size int64
		ids := make([]string, len(segs))
		for i, s := range segs {
			size += s.Bytes
			ids[i] = strings.Trim(strings.TrimSpace(s.ID), "<>")
		}
		if size > bestBytes {
			best, bestBytes = nzbFile{Subject: f.Subject, Segments: ids}, size
		}
	}
	if bestBytes < 0 {
		return nzbFile{}, errors.New("nzb has no non-par2 file with segments")
	}
	return best, nil
}

// nzbChoice is a parsed NZB, or why it couldn't be parsed.
type nzbChoice struct {
	file nzbFile
	err  error
}

// nntpDriver times fetching one article of the target's NZB over a fresh
// connection: the provider floor beneath infinidysk.
type nntpDriver struct {
	cfg  config.UsenetConfig
	log  *slog.Logger
	nzbs map[string]nzbChoice // by NZB path, parsed once
}

func (n *nntpDriver) measure(ctx context.Context, t config.Target, at position) (time.Duration, error) {
	nzb, ok := n.nzbs[t.NZB]
	if !ok {
		nzb.file, nzb.err = readNZB(t.NZB)
		n.nzbs[t.NZB] = nzb
	}
	if nzb.err != nil {
		return 0, nzb.err
	}
	f, err := at.fraction()
	if err != nil {
		return 0, err
	}
	id := nzb.file.segment(f)
	n.log.Debug("nntp body", "host", n.cfg.Host, "message_id", id)
	start := time.Now()
	if err := n.fetch(ctx, id); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, err
	}
	return time.Since(start), nil
}

func readNZB(path string) (nzbFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nzbFile{}, err
	}
	defer f.Close()
	return parseNZB(f)
}

// fetch connects, authenticates, reads the article body and quits.
func (n *nntpDriver) fetch(ctx context.Context, id string) error {
	addr := net.JoinHostPort(n.cfg.Host, strconv.Itoa(n.cfg.Port))
	var conn net.Conn
	var err error
	if n.cfg.TLS {
		d := tls.Dialer{Config: &tls.Config{ServerName: n.cfg.Host}}
		conn, err = d.DialContext(ctx, "tcp", addr)
	} else {
		var d net.Dialer
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("nntp connect: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	c := textproto.NewConn(conn)
	if _, _, err := c.ReadCodeLine(20); err != nil {
		return fmt.Errorf("nntp greeting: %w", err)
	}
	if n.cfg.Username != "" {
		code, msg, err := command(c, 0, "AUTHINFO USER %s", n.cfg.Username)
		switch {
		case err != nil:
			return fmt.Errorf("nntp auth: %w", err)
		case code == 381:
			if _, _, err := command(c, 281, "AUTHINFO PASS %s", n.cfg.Password); err != nil {
				return fmt.Errorf("nntp auth: %w", err)
			}
		case code != 281:
			return fmt.Errorf("nntp auth: %d %s", code, msg)
		}
	}
	if _, _, err := command(c, 222, "BODY <%s>", id); err != nil {
		return fmt.Errorf("nntp BODY <%s>: %w", id, err)
	}
	if _, err := io.Copy(io.Discard, c.DotReader()); err != nil {
		return fmt.Errorf("nntp BODY <%s>: %w", id, err)
	}
	command(c, 205, "QUIT") // the article arrived; a rude goodbye isn't a failure
	return nil
}

// command sends one line and reads the status reply; expect 0 accepts any code.
func command(c *textproto.Conn, expect int, format string, args ...any) (int, string, error) {
	if err := c.PrintfLine(format, args...); err != nil {
		return 0, "", err
	}
	return c.ReadCodeLine(expect)
}
