package profiler_test

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
)

// fakeStack is a tiny jellyfin -> rclone -> infinidysk -> usenet stack
// serving one generated 10 second video.
type fakeStack struct {
	cfg *config.Config

	mu         sync.Mutex
	forgets    []string // files passed to vfs/forget, in order
	bodies     []string // message IDs fetched with BODY, in order
	challenges int      // infinidysk requests turned away for lack of credentials
}

const (
	itemID     = "item0123"
	apiKey     = "jf-key-7f3a"
	videoPath  = "movies/Test Movie (2024)/test movie #1.mkv"
	dyskUser   = "dysk"
	dyskPass   = "dysk-pass"
	rcUser     = "rc"
	rcPass     = "rc-pass"
	newsUser   = "news"
	newsPass   = "news-pass"
	nSegments  = 10
	videoSecs  = 10
	targetName = "test-movie"
)

func segmentID(n int) string { return fmt.Sprintf("seg%d@test", n) }

func newFakeStack(t *testing.T) *fakeStack {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	s := &fakeStack{}
	root := t.TempDir()
	video := filepath.Join(root, filepath.FromSlash(videoPath))
	if err := os.MkdirAll(filepath.Dir(video), 0o755); err != nil {
		t.Fatal(err)
	}
	gen := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc=duration=%d:size=320x240:rate=25", videoSecs),
		"-c:v", "mpeg4", "-g", "25", video)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generating test video: %v\n%s", err, out)
	}

	jellyfin := http.NewServeMux()
	jellyfin.HandleFunc("GET /Videos/{id}/stream", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Get("api_key") != apiKey:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case r.PathValue("id") != itemID || r.URL.Query().Get("static") != "true":
			http.NotFound(w, r)
		default:
			http.ServeFile(w, r, video)
		}
	})
	jf := httptest.NewServer(jellyfin)
	t.Cleanup(jf.Close)

	files := http.FileServer(http.Dir(root))
	dysk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != dyskUser || p != dyskPass {
			s.mu.Lock()
			s.challenges++
			s.mu.Unlock()
			w.Header().Set("WWW-Authenticate", `Basic realm="infinidysk"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(dysk.Close)

	rcMux := http.NewServeMux()
	rcAuth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if u, p, ok := r.BasicAuth(); !ok || u != rcUser || p != rcPass {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	rcMux.HandleFunc("POST /rc/noop", rcAuth(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	rcMux.HandleFunc("POST /vfs/stats", rcAuth(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"diskCache":{},"opt":{"CacheMode":"full"}}`))
	}))
	rcMux.HandleFunc("POST /vfs/forget", rcAuth(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ File string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.forgets = append(s.forgets, in.File)
		s.mu.Unlock()
		w.Write([]byte(`{"forgotten":[]}`))
	}))
	rc := httptest.NewServer(rcMux)
	t.Cleanup(rc.Close)

	nntp := s.serveNNTP(t)
	nzb := filepath.Join(t.TempDir(), "test.nzb")
	if err := os.WriteFile(nzb, []byte(testNZB()), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Jellyfin = config.JellyfinConfig{URL: jf.URL, APIKey: apiKey}
	cfg.Rclone = config.RcloneConfig{MountPath: root, RCURL: rc.URL, RCUser: rcUser, RCPassword: rcPass}
	cfg.Infinidysk = config.InfinidyskConfig{URL: dysk.URL, Username: dyskUser, Password: dyskPass}
	cfg.Usenet = config.UsenetConfig{Host: "127.0.0.1", Port: nntp.Port, Username: newsUser, Password: newsPass}
	cfg.Profile.Iterations = 2
	cfg.Profile.Warmup = 1
	cfg.Profile.Cooldown = 0
	cfg.Profile.Timeout = config.Duration(30 * time.Second)
	cfg.Profile.ColdCache = true
	cfg.Profile.SeekPoints, _ = config.ParseSeekPoints("10%,50%,90%,4s")
	cfg.Targets = []config.Target{{Name: targetName, JellyfinItemID: itemID, Path: videoPath, NZB: nzb}}
	if err := cfg.Finalize(); err != nil {
		t.Fatalf("fake stack config: %v", err)
	}
	s.cfg = cfg
	return s
}

// testNZB lists the video in nSegments articles, plus a larger .par2 set
// that must never be chosen.
func testNZB() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
 <file poster="p" date="1" subject="[1/2] &quot;test.par2&quot; yEnc (1/2)">
  <groups><group>alt.binaries.test</group></groups>
  <segments>
   <segment bytes="9000000" number="1">par1@test</segment>
   <segment bytes="9000000" number="2">par2@test</segment>
  </segments>
 </file>
 <file poster="p" date="1" subject="[2/2] &quot;test movie.mkv&quot; yEnc (1/10)">
  <groups><group>alt.binaries.test</group></groups>
  <segments>
`)
	// Written in reverse to prove segments are ordered by number.
	for n := nSegments; n >= 1; n-- {
		fmt.Fprintf(&b, "   <segment bytes=\"700000\" number=\"%d\">%s</segment>\n", n, segmentID(n))
	}
	b.WriteString("  </segments>\n </file>\n</nzb>\n")
	return b.String()
}

// serveNNTP runs a minimal NNTP server holding the video's articles.
func (s *fakeStack) serveNNTP(t *testing.T) *net.TCPAddr {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.nntpSession(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr)
}

func (s *fakeStack) nntpSession(conn net.Conn) {
	defer conn.Close()
	c := textproto.NewConn(conn)
	c.PrintfLine("200 fake news ready")
	authed := false
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(cmd) {
		case "AUTHINFO":
			switch arg {
			case "USER " + newsUser:
				c.PrintfLine("381 password required")
			case "PASS " + newsPass:
				authed = true
				c.PrintfLine("281 ok")
			default:
				c.PrintfLine("481 rejected")
			}
		case "BODY":
			id := strings.Trim(arg, "<>")
			known := false
			for n := 1; n <= nSegments; n++ {
				known = known || id == segmentID(n)
			}
			switch {
			case !authed:
				c.PrintfLine("480 auth required")
			case !known:
				c.PrintfLine("430 no such article")
			default:
				s.mu.Lock()
				s.bodies = append(s.bodies, id)
				s.mu.Unlock()
				c.PrintfLine("222 0 <%s>", id)
				w := c.DotWriter()
				fmt.Fprintf(w, "=ybegin part=1 line=128 size=64 name=test.mkv\r\n%s\r\n=yend\r\n", strings.Repeat("x", 64))
				w.Close()
			}
		case "QUIT":
			c.PrintfLine("205 bye")
			return
		default:
			c.PrintfLine("500 what?")
		}
	}
}

func (s *fakeStack) forgetCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.forgets...)
}

func (s *fakeStack) bodyCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func (s *fakeStack) authChallenges() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.challenges
}
