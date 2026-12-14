package profiler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackellisw/nzbfirstframe/internal/config"
)

// rcClient calls rclone's remote-control API, used to forget a file's
// directory entry before each run so rclone looks it up again.
type rcClient struct {
	cfg config.RcloneConfig
	log *slog.Logger
}

// forget drops path from the VFS directory cache. It doesn't evict cached
// file data; rc has no command for that.
func (c *rcClient) forget(ctx context.Context, path string) error {
	return c.call(ctx, "vfs/forget", map[string]string{"file": path}, nil)
}

// cachesReads reports whether the mount keeps read data in a disk cache
// (--vfs-cache-mode full), which forget can't clear. rclone reports the mode
// as a name in recent versions and as a number (full = 3) in older ones.
func (c *rcClient) cachesReads(ctx context.Context) (bool, error) {
	var stats struct {
		Opt struct{ CacheMode json.RawMessage }
	}
	if err := c.call(ctx, "vfs/stats", map[string]string{}, &stats); err != nil {
		return false, err
	}
	mode := strings.Trim(string(stats.Opt.CacheMode), `"`)
	return mode == "full" || mode == "3", nil
}

// noop checks that rc is reachable and the credentials work.
func (c *rcClient) noop(ctx context.Context) error {
	return c.call(ctx, "rc/noop", map[string]string{}, nil)
}

// call posts params to an rc method and decodes the reply into out, if set.
func (c *rcClient) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.log.Debug("rc", "method", method, "params", string(body))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.RCURL, "/")+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.RCUser != "" || c.cfg.RCPassword != "" {
		req.SetBasicAuth(c.cfg.RCUser, c.cfg.RCPassword)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("rc %s: %w", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		if out == nil {
			io.Copy(io.Discard, resp.Body)
			return nil
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
	// rclone reports failures as {"error": "..."}.
	var rcErr struct{ Error string }
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if json.Unmarshal(raw, &rcErr) == nil && rcErr.Error != "" {
		return fmt.Errorf("rc %s: %s: %s", method, resp.Status, rcErr.Error)
	}
	return fmt.Errorf("rc %s: %s", method, resp.Status)
}
