package profiler

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLiveProgressNeverWraps(t *testing.T) {
	var buf bytes.Buffer
	p := progress{w: &buf, live: true, width: 40}
	p.status("infinidysk", "The.Long.Release.Name.2024.2160p.UHD.BluRay.REMUX.mkv", "seek 50%", "run 3/5")
	p.status("rclone", "short", "startup")
	for _, line := range strings.Split(buf.String(), "\r\x1b[K")[1:] {
		if n := utf8.RuneCountInString(line); n >= 40 {
			t.Errorf("line is %d columns on a 40-column terminal: %q", n, line)
		}
	}
	if !strings.Contains(buf.String(), "  rclone · short · startup") {
		t.Errorf("short line was changed: %q", buf.String())
	}
}
