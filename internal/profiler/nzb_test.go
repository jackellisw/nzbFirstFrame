package profiler

import (
	"strings"
	"testing"

	"github.com/jackellisw/nzbfirstframe/internal/config"
)

const nzbDoc = `<?xml version="1.0" encoding="UTF-8"?>
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
 <file subject="&quot;movie.par2&quot; yEnc (1/1)">
  <segments><segment bytes="99999999" number="1">par@x</segment></segments>
 </file>
 <file subject="&quot;movie.nfo&quot; yEnc (1/1)">
  <segments><segment bytes="100" number="1">nfo@x</segment></segments>
 </file>
 <file subject="&quot;movie.mkv&quot; yEnc (1/5)">
  <segments>
   <segment bytes="1000" number="3"> &lt;s3@x&gt; </segment>
   <segment bytes="1000" number="1">s1@x</segment>
   <segment bytes="1000" number="5">s5@x</segment>
   <segment bytes="1000" number="2">s2@x</segment>
   <segment bytes="1000" number="4">s4@x</segment>
  </segments>
 </file>
</nzb>`

func TestNZBSegmentChoice(t *testing.T) {
	f, err := parseNZB(strings.NewReader(nzbDoc))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fraction float64
		want     string
	}{
		{0, "s1@x"},     // startup
		{0.1, "s1@x"},   // round(0.4) = 0
		{0.5, "s3@x"},   // round(2.0) = 2
		{0.9, "s5@x"},   // round(3.6) = 4
		{1, "s5@x"},     // end
		{0.375, "s3@x"}, // round(1.5) rounds half away from zero
	} {
		if got := f.segment(tc.fraction); got != tc.want {
			t.Errorf("segment(%v) = %q, want %q", tc.fraction, got, tc.want)
		}
	}
}

func TestNZBWithoutAPlayableFile(t *testing.T) {
	_, err := parseNZB(strings.NewReader(`<nzb><file subject="x.par2"><segments><segment bytes="1" number="1">a@b</segment></segments></file></nzb>`))
	if err == nil {
		t.Fatal("want an error for an NZB holding only par2 files")
	}
}

func TestRedactorMasksPasswordInInfinidyskURL(t *testing.T) {
	for _, pass := range []string{"hunter2", "pa:ss&1", "p@ss!", "a b/c?d#e"} {
		cfg := &config.Config{Infinidysk: config.InfinidyskConfig{URL: "http://dysk.test", Username: "u", Password: pass}}
		in := infinidyskInput(cfg.Infinidysk)(config.Target{Path: "movies/x.mkv"})
		if got, want := secretRedactor(cfg)(in), "http://u:***@dysk.test/movies/x.mkv"; got != want {
			t.Errorf("password %q: redacted %q, want %q", pass, got, want)
		}
	}
}
