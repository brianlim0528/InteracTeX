package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/compile"
	"github.com/brianlim0528/InteracTeX/helper/project"
	"github.com/brianlim0528/InteracTeX/helper/session"
	"github.com/brianlim0528/InteracTeX/helper/synctex"
)

const token = "tok123"

type okBuilder struct{}

func (okBuilder) Build(ctx context.Context, p project.Project, engine string) compile.Result {
	pdf := filepath.Join(p.Root, "main.pdf")
	os.WriteFile(pdf, []byte("%PDF-test"), 0o644)
	return compile.Result{OK: true, PDF: pdf, Engine: engine}
}

type env struct {
	p    project.Project
	s    *session.Session
	ts   *httptest.Server
	mu   sync.Mutex
	argv []string // last synctex argv
	out  string   // synctex output to return
}

const introText = "i1\ni2\n\np1\np2\n\ni7\ni8\n"

func setup(t *testing.T) *env {
	t.Helper()
	root := filepath.Join(t.TempDir(), "my paper")
	os.MkdirAll(filepath.Join(root, "chap"), 0o755)
	os.WriteFile(filepath.Join(root, "main.tex"), []byte("a\nb\n\nc\nd\n"), 0o644)
	os.WriteFile(filepath.Join(root, "chap", "intro.tex"), []byte(introText), 0o644)
	p := project.Project{Root: root, Main: filepath.Join(root, "main.tex")}
	s := session.New(p, okBuilder{}, synctex.Bridge{}, "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	for deadline := time.Now().Add(3 * time.Second); ; {
		if _, v := s.PDF(); v > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no initial build")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e := &env{p: p, s: s, out: "Input:./chap/intro.tex\nLine:4\n"}
	b := synctex.Bridge{Run: func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.argv = argv
		return []byte(e.out), nil
	}}
	e.ts = httptest.NewServer(New(s, b, token, Options{}))
	t.Cleanup(e.ts.Close)
	return e
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (e *env) do(t *testing.T, method, path, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	c := &http.Client{CheckRedirect: noRedirect}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

var auth = map[string]string{"X-Texview-Token": token}

func (e *env) post(t *testing.T, path string, v any) *http.Response {
	b, _ := json.Marshal(v)
	return e.do(t, "POST", path, string(b), map[string]string{"X-Texview-Token": token, "Content-Type": "application/json"})
}

func body(t *testing.T, r *http.Response) string {
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func TestOpenSetsCookieOnce(t *testing.T) {
	e := setup(t)
	if r := e.do(t, "GET", "/open?t=wrong", "", nil); r.StatusCode != 403 {
		t.Fatalf("wrong token: %d", r.StatusCode)
	}
	r := e.do(t, "GET", "/open?t="+token, "", nil)
	if r.StatusCode != http.StatusFound || r.Header.Get("Location") != "/" {
		t.Fatalf("open: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	var ck *http.Cookie
	for _, c := range r.Cookies() {
		if c.Name == e.cookieName() {
			ck = c
		}
	}
	if ck == nil || ck.Value == "" || ck.Value == token || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" {
		t.Fatalf("cookie = %+v (raw %q)", ck, r.Header.Get("Set-Cookie"))
	}
	// The link is reusable: another browser (no cookie) signs in with it too.
	if r := e.do(t, "GET", "/open?t="+token, "", nil); r.StatusCode != http.StatusFound {
		t.Fatalf("token reuse without cookie: %d, want 302", r.StatusCode)
	}
	// Reopening the same URL in a browser that already has the cookie works.
	cookie := map[string]string{"Cookie": e.cookieName() + "=" + ck.Value}
	if r := e.do(t, "GET", "/open?t="+token, "", cookie); r.StatusCode != http.StatusFound {
		t.Fatalf("reopen with cookie: %d", r.StatusCode)
	}
	if r := e.do(t, "GET", "/pdf", "", cookie); r.StatusCode != 200 {
		t.Fatalf("cookie auth: %d", r.StatusCode)
	}
	if r := e.do(t, "GET", "/", "", cookie); r.StatusCode != 200 || !strings.Contains(body(t, r), "<html") {
		t.Fatalf("index: %d", r.StatusCode)
	}
}

func TestNoCookie403(t *testing.T) {
	e := setup(t)
	for _, path := range []string{"/pdf", "/", "/events", "/static/index.html"} {
		if r := e.do(t, "GET", path, "", nil); r.StatusCode != 403 {
			t.Errorf("%s without auth: %d", path, r.StatusCode)
		}
	}
	if r := e.do(t, "GET", "/pdf", "", map[string]string{"Cookie": e.cookieName() + "=forged"}); r.StatusCode != 403 {
		t.Errorf("forged cookie: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/engine", `{"engine":"xelatex"}`, nil); r.StatusCode != 403 {
		t.Errorf("POST without auth: %d", r.StatusCode)
	}
}

func TestHeaderTokenWorks(t *testing.T) {
	e := setup(t)
	r := e.do(t, "GET", "/pdf", "", auth)
	if r.StatusCode != 200 || body(t, r) != "%PDF-test" {
		t.Fatalf("pdf: %d", r.StatusCode)
	}
	if r.Header.Get("Cache-Control") != "no-store" || r.Header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("headers: %v", r.Header)
	}
}

// TestPDFVersionHeader: /pdf says which version its bytes are, whatever ?v
// asked for, so the viewer can match change boxes to the PDF it shows.
func TestPDFVersionHeader(t *testing.T) {
	e := setup(t)
	_, v := e.s.PDFData()
	for _, path := range []string{"/pdf", "/pdf?v=99"} {
		r := e.do(t, "GET", path, "", auth)
		if got := r.Header.Get("X-Texview-Version"); got != fmt.Sprint(v) {
			t.Fatalf("%s: X-Texview-Version = %q, want %d", path, got, v)
		}
	}
}

func TestCrossOriginPost403(t *testing.T) {
	e := setup(t)
	r := e.do(t, "POST", "/engine", `{"engine":"xelatex"}`,
		map[string]string{"X-Texview-Token": token, "Origin": "http://127.0.0.1:1"})
	if r.StatusCode != 403 {
		t.Fatalf("cross-origin POST: %d", r.StatusCode)
	}
}

func save(file string, start, end int, original, text string) map[string]any {
	return map[string]any{"file": file, "start": start, "end": end, "original": original, "text": text}
}

func readFile(t *testing.T, path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSaveOK(t *testing.T) {
	e := setup(t)
	r := e.post(t, "/save", save("chap/intro.tex", 4, 5, "p1\np2", "P1\nP2\n"))
	if r.StatusCode != 204 {
		t.Fatalf("save: %d %s", r.StatusCode, body(t, r))
	}
	if got := readFile(t, filepath.Join(e.p.Root, "chap", "intro.tex")); got != "i1\ni2\n\nP1\nP2\n\ni7\ni8\n" {
		t.Fatalf("file = %q (one trailing newline of the payload must be trimmed)", got)
	}
}

func TestSaveEmptyDeletes(t *testing.T) {
	e := setup(t)
	if r := e.post(t, "/save", save("chap/intro.tex", 4, 5, "p1\np2", "")); r.StatusCode != 204 {
		t.Fatalf("save: %d", r.StatusCode)
	}
	if got := readFile(t, filepath.Join(e.p.Root, "chap", "intro.tex")); got != "i1\ni2\n\n\ni7\ni8\n" {
		t.Fatalf("file = %q", got)
	}
}

func TestSaveConflict409(t *testing.T) {
	e := setup(t)
	path := filepath.Join(e.p.Root, "chap", "intro.tex")
	changed := "i1\ni2\n\np1 edited by claude\np2\n\ni7\ni8\n"
	os.WriteFile(path, []byte(changed), 0o644)
	r := e.post(t, "/save", save("chap/intro.tex", 4, 5, "p1\np2", "mine"))
	if r.StatusCode != 409 || !strings.Contains(body(t, r), `"error":"conflict"`) {
		t.Fatalf("save: %d", r.StatusCode)
	}
	if got := readFile(t, path); got != changed {
		t.Fatalf("file written despite conflict: %q", got)
	}
	// File shrank below the range: also a conflict.
	os.WriteFile(path, []byte("i1\n"), 0o644)
	if r := e.post(t, "/save", save("chap/intro.tex", 4, 5, "p1\np2", "mine")); r.StatusCode != 409 {
		t.Fatalf("shrunk file: %d", r.StatusCode)
	}
}

func TestSaveOutside403(t *testing.T) {
	e := setup(t)
	outside := filepath.Join(filepath.Dir(e.p.Root), "x.tex")
	os.WriteFile(outside, []byte("secret\n"), 0o644)
	for _, f := range []string{"../x.tex", outside, "chap/../../x.tex", "main.pdf", "notes.txt"} {
		if r := e.post(t, "/save", save(f, 1, 1, "secret", "pwned")); r.StatusCode != 403 {
			t.Errorf("%q: %d, want 403", f, r.StatusCode)
		}
	}
	if got := readFile(t, outside); got != "secret\n" {
		t.Fatalf("outside file changed: %q", got)
	}
}

func TestSaveBadRequest(t *testing.T) {
	e := setup(t)
	if r := e.post(t, "/save", save("main.tex", 0, 1, "a", "x")); r.StatusCode != 400 {
		t.Errorf("start 0: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/save", "{not json", auth); r.StatusCode != 400 {
		t.Errorf("bad json: %d", r.StatusCode)
	}
	if r := e.post(t, "/save", save("missing.tex", 1, 1, "a", "x")); r.StatusCode != 404 {
		t.Errorf("missing file: %d", r.StatusCode)
	}
}

func TestSaveWriteFailureRetryable(t *testing.T) {
	e := setup(t)
	path := filepath.Join(e.p.Root, "chap", "intro.tex")
	if runtime.GOOS == "windows" {
		// An open handle without FILE_SHARE_DELETE blocks the rename, as an
		// editor or OneDrive lock would.
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
	} else {
		if os.Getuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		dir := filepath.Dir(path)
		os.Chmod(dir, 0o555)
		defer os.Chmod(dir, 0o755)
	}
	r := e.post(t, "/save", save("chap/intro.tex", 4, 5, "p1\np2", "x"))
	if r.StatusCode != http.StatusServiceUnavailable || r.Header.Get("Retry-After") == "" {
		t.Fatalf("write failure: %d %s, want 503 with Retry-After", r.StatusCode, body(t, r))
	}
	if got := readFile(t, path); got != introText {
		t.Fatalf("file changed: %q", got)
	}
}

func TestReverseIncludedFile(t *testing.T) {
	e := setup(t)
	r := e.post(t, "/reverse", map[string]any{"page": 2, "x": 100.5, "y": 200})
	if r.StatusCode != 200 {
		t.Fatalf("reverse: %d %s", r.StatusCode, body(t, r))
	}
	var got struct {
		File  string `json:"file"`
		Line  int    `json:"line"`
		Block struct {
			Start int    `json:"start"`
			End   int    `json:"end"`
			Text  string `json:"text"`
		} `json:"block"`
		Before []string `json:"before"`
		After  []string `json:"after"`
	}
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.File != "chap/intro.tex" || got.Line != 4 || got.Block.Start != 4 || got.Block.End != 5 || got.Block.Text != "p1\np2" {
		t.Fatalf("got %+v", got)
	}
	if fmt.Sprint(got.Before) != fmt.Sprint([]string{"i2", ""}) || fmt.Sprint(got.After) != fmt.Sprint([]string{"", "i7"}) {
		t.Fatalf("context = %q / %q", got.Before, got.After)
	}
	e.mu.Lock()
	argv := e.argv
	e.mu.Unlock()
	pdf, _ := e.s.PDF()
	if strings.Join(argv[1:], " ") != "edit -o 2:100.5:200:"+pdf {
		t.Fatalf("synctex argv = %q", argv)
	}
}

func TestReverseOutside403(t *testing.T) {
	e := setup(t)
	e.mu.Lock()
	e.out = "Input:" + filepath.Join(filepath.Dir(e.p.Root), "x.tex") + "\nLine:1\n"
	e.mu.Unlock()
	if r := e.post(t, "/reverse", map[string]any{"page": 1, "x": 1, "y": 1}); r.StatusCode != 403 {
		t.Fatalf("reverse outside: %d", r.StatusCode)
	}
	e.mu.Lock()
	e.out = ""
	e.mu.Unlock()
	if r := e.post(t, "/reverse", map[string]any{"page": 1, "x": 1, "y": 1}); r.StatusCode != 404 {
		t.Fatalf("reverse nothing: %d", r.StatusCode)
	}
}

func TestEngineAndHint(t *testing.T) {
	e := setup(t)
	if r := e.post(t, "/engine", map[string]string{"engine": "XeLaTeX"}); r.StatusCode != 204 {
		t.Fatalf("engine: %d", r.StatusCode)
	}
	if r := e.post(t, "/engine", map[string]string{"engine": "foo"}); r.StatusCode != 400 {
		t.Fatalf("bad engine: %d", r.StatusCode)
	}
	if r := e.post(t, "/hint", map[string]string{"file": filepath.Join(e.p.Root, "main.tex")}); r.StatusCode != 204 {
		t.Fatalf("hint: %d", r.StatusCode)
	}
	if r := e.post(t, "/hint", map[string]string{"file": "../x.tex"}); r.StatusCode != 403 {
		t.Fatalf("hint outside: %d", r.StatusCode)
	}
}

func TestEventsSendsStatusOnConnect(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/events", nil)
	req.Header.Set("X-Texview-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type %q", ct)
	}
	br := bufio.NewReader(resp.Body)
	var lines []string
	for len(lines) < 9 {
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v (got %q)", err, lines)
		}
		lines = append(lines, strings.TrimRight(l, "\n"))
	}
	if lines[0] != "event: session" || !strings.HasPrefix(lines[1], `data: {"gen":0,"page":`) {
		t.Fatalf("session event = %q", lines[:3])
	}
	lines = lines[3:]
	if lines[0] != "event: status" || !strings.HasPrefix(lines[1], "data: {\"state\":") || lines[2] != "" {
		t.Fatalf("first event = %q", lines[:3])
	}
	if lines[3] != "event: build" || !strings.Contains(lines[4], `"ok":true`) || !strings.Contains(lines[4], `"version":1`) {
		t.Fatalf("second event = %q", lines[3:])
	}
}

func TestTwoHelpersShareCookieJar(t *testing.T) {
	a, b := setup(t), setup(t)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	for _, e := range []*env{a, b} {
		r, err := c.Get(e.ts.URL + "/open?t=" + token)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("open %s: %d", e.ts.URL, r.StatusCode)
		}
	}
	for _, e := range []*env{a, b} {
		r, err := c.Get(e.ts.URL + "/pdf")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("%s locked out after the other helper's /open: %d", e.ts.URL, r.StatusCode)
		}
	}
}

func TestHostCheck(t *testing.T) {
	e := setup(t)
	port := e.ts.URL[strings.LastIndex(e.ts.URL, ":")+1:]
	for host, want := range map[string]int{
		"evil.example:" + port: 403,
		"127.0.0.1:1":          403,
		"localhost:" + port:    200,
		"127.0.0.1:" + port:    200,
	} {
		req, _ := http.NewRequest("GET", e.ts.URL+"/pdf", nil)
		req.Host = host
		req.Header.Set("X-Texview-Token", token)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != want {
			t.Errorf("Host %q: %d, want %d", host, r.StatusCode, want)
		}
	}
	req, _ := http.NewRequest("GET", e.ts.URL+"/open?t="+token, nil)
	req.Host = "evil.example:" + port
	c := &http.Client{CheckRedirect: noRedirect}
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Errorf("/open with bad Host: %d", r.StatusCode)
	}
}

func TestSaveIntoEmptyFile(t *testing.T) {
	e := setup(t)
	path := filepath.Join(e.p.Root, "chap", "empty.tex")
	os.WriteFile(path, nil, 0o644)
	e.mu.Lock()
	e.out = "Input:./chap/empty.tex\nLine:1\n"
	e.mu.Unlock()
	r := e.post(t, "/reverse", map[string]any{"page": 1, "x": 1, "y": 1})
	var got struct {
		Block struct {
			Start, End int
			Text       string
		} `json:"block"`
	}
	json.NewDecoder(r.Body).Decode(&got)
	if r.StatusCode != 200 || got.Block.Start != 1 || got.Block.End != 1 || got.Block.Text != "" {
		t.Fatalf("reverse: %d %+v", r.StatusCode, got)
	}
	if r := e.post(t, "/save", save("chap/empty.tex", 1, 1, "", "new text\n")); r.StatusCode != 204 {
		t.Fatalf("save: %d %s", r.StatusCode, body(t, r))
	}
	if got := readFile(t, path); got != "new text" {
		t.Fatalf("file = %q", got)
	}
}

func (e *env) cookieName() string {
	return "texview_" + e.ts.URL[strings.LastIndex(e.ts.URL, ":")+1:]
}

func TestStaticServesViewer(t *testing.T) {
	e := setup(t)
	cases := map[string]string{
		"/":                                "text/html",
		"/static/app.js":                   "text/javascript",
		"/static/style.css":                "text/css",
		"/static/vendor/pdfjs/pdf.min.mjs": "text/javascript",
		"/static/vendor/pdfjs/pdf.worker.min.mjs": "text/javascript",
	}
	for path, ctype := range cases {
		r := e.do(t, "GET", path, "", auth)
		if r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), ctype) {
			t.Errorf("%s: %d %q, want 200 %s", path, r.StatusCode, r.Header.Get("Content-Type"), ctype)
		}
	}
	if r := e.do(t, "GET", "/static/app.js", "", nil); r.StatusCode != 403 {
		t.Errorf("static without auth: %d", r.StatusCode)
	}
}

func TestBlockByFileLine(t *testing.T) {
	e := setup(t)
	r := e.post(t, "/block", map[string]any{"file": "chap/intro.tex", "line": 5})
	if r.StatusCode != 200 {
		t.Fatalf("status %d: %s", r.StatusCode, body(t, r))
	}
	var got reverseResp
	json.NewDecoder(r.Body).Decode(&got)
	if got.File != "chap/intro.tex" || got.Block.Start != 4 || got.Block.End != 5 || got.Block.Text != "p1\np2" {
		t.Fatalf("got %+v", got)
	}
	if r := e.post(t, "/block", map[string]any{"file": "../x.tex", "line": 1}); r.StatusCode != 403 {
		t.Fatalf("outside: %d", r.StatusCode)
	}
	if r := e.post(t, "/block", map[string]any{"file": "main.tex", "line": 0}); r.StatusCode != 400 {
		t.Fatalf("line 0: %d", r.StatusCode)
	}
}

// TestSourceViewRoutes: /files lists sources main-first, /file returns a
// whole file as a block that /save replaces, /forward maps a line (falling
// back to a nearby line when the exact one has no box).
func TestSourceViewRoutes(t *testing.T) {
	e := setup(t)
	os.WriteFile(filepath.Join(e.p.Root, "notes.txt"), []byte("x"), 0o644)
	var files struct {
		Main  string   `json:"main"`
		Files []string `json:"files"`
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		r := e.do(t, "GET", "/files", "", auth)
		json.NewDecoder(r.Body).Decode(&files)
		if len(files.Files) == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if files.Main != "main.tex" || strings.Join(files.Files, ",") != "main.tex,chap/intro.tex" {
		t.Fatalf("files = %+v", files)
	}

	r := e.post(t, "/file", map[string]any{"file": "chap/intro.tex"})
	var got struct {
		File  string `json:"file"`
		Block struct {
			Start, End int
			Text       string
		} `json:"block"`
	}
	json.NewDecoder(r.Body).Decode(&got)
	if r.StatusCode != 200 || got.Block.Start != 1 || got.Block.End != 8 || got.Block.Text+"\n" != introText {
		t.Fatalf("file: %d %+v", r.StatusCode, got)
	}
	if r := e.post(t, "/file", map[string]any{"file": "../outside.tex"}); r.StatusCode != 403 {
		t.Fatalf("outside file: %d", r.StatusCode)
	}
	if r := e.post(t, "/save", save("chap/intro.tex", 1, got.Block.End, got.Block.Text, "whole\nnew\n")); r.StatusCode != 204 {
		t.Fatalf("save whole file: %d %s", r.StatusCode, body(t, r))
	}
	if s := readFile(t, filepath.Join(e.p.Root, "chap", "intro.tex")); s != "whole\nnew\n" {
		t.Fatalf("file after save = %q", s)
	}

	// line 3 maps to nothing, line 4 to a box: /forward falls back to 4.
	var tried []string
	e.mu.Lock()
	e.out = ""
	e.mu.Unlock()
	b := synctex.Bridge{Run: func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		tried = append(tried, strings.SplitN(argv[3], ":", 2)[0])
		if strings.HasPrefix(argv[3], "4:") {
			return []byte("Page:2\nh:72\nv:110\nW:100\nH:10\n"), nil
		}
		return nil, nil
	}}
	ts := httptest.NewServer(New(e.s, b, token, Options{}))
	defer ts.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/forward", strings.NewReader(`{"file":"main.tex","line":3}`))
	req.Header.Set(tokenHeader, token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var fw struct {
		Boxes []synctex.Box `json:"boxes"`
	}
	json.NewDecoder(resp.Body).Decode(&fw)
	if resp.StatusCode != 200 || len(fw.Boxes) != 1 || fw.Boxes[0].Page != 2 {
		t.Fatalf("forward: %d %+v (tried %v)", resp.StatusCode, fw, tried)
	}
}

// TestBlockPrevNext: the nearest non-blank lines around the block, past any
// number of blank lines; none at the file's ends.
func TestBlockPrevNext(t *testing.T) {
	e := setup(t)
	os.WriteFile(filepath.Join(e.p.Root, "chap", "gaps.tex"), []byte("top\n\n\n\nmid1\nmid2\n\n\n\nbottom\n"), 0o644)
	type cl struct {
		Line int
		Text string
	}
	var got struct {
		Block      struct{ Start, End int }
		Prev, Next *cl
	}
	r := e.post(t, "/block", map[string]any{"file": "chap/gaps.tex", "line": 5})
	json.NewDecoder(r.Body).Decode(&got)
	if got.Block.Start != 5 || got.Prev == nil || *got.Prev != (cl{1, "top"}) || got.Next == nil || *got.Next != (cl{10, "bottom"}) {
		t.Fatalf("mid block: %+v prev=%+v next=%+v", got.Block, got.Prev, got.Next)
	}
	got.Prev, got.Next = nil, nil
	r = e.post(t, "/block", map[string]any{"file": "chap/gaps.tex", "line": 1})
	json.NewDecoder(r.Body).Decode(&got)
	if got.Prev != nil || got.Next == nil || got.Next.Line != 5 {
		t.Fatalf("top block: prev=%+v next=%+v", got.Prev, got.Next)
	}
}

// TestTrack: the popup's block is followed across an outside change.
func TestTrack(t *testing.T) {
	e := setup(t)
	path := filepath.Join(e.p.Root, "chap", "intro.tex")
	old := strings.TrimSuffix(introText, "\n") // "i1\ni2\n\np1\np2\n\ni7\ni8"
	type resp struct {
		Block struct {
			Start, End int
			Text       string
		}
		Touched, Gone bool
		Full          string
	}
	track := func() resp {
		var got resp
		r := e.post(t, "/track", map[string]any{"file": "chap/intro.tex", "start": 4, "end": 5, "old": old})
		if r.StatusCode != 200 {
			t.Fatalf("track: %d %s", r.StatusCode, body(t, r))
		}
		json.NewDecoder(r.Body).Decode(&got)
		return got
	}
	// moved by an insert above, text unchanged
	os.WriteFile(path, []byte("new\ni1\ni2\n\np1\np2\n\ni7\ni8\n"), 0o644)
	if g := track(); g.Touched || g.Block.Start != 5 || g.Block.End != 6 || g.Block.Text != "p1\np2" {
		t.Fatalf("moved: %+v", g)
	}
	// changed inside
	os.WriteFile(path, []byte("i1\ni2\n\np1\np2 by claude\nextra\n\ni7\ni8\n"), 0o644)
	if g := track(); !g.Touched || g.Block.Start != 4 || g.Block.End != 6 || g.Block.Text != "p1\np2 by claude\nextra" || g.Full != "i1\ni2\n\np1\np2 by claude\nextra\n\ni7\ni8" {
		t.Fatalf("changed: %+v", g)
	}
	// deleted
	os.WriteFile(path, []byte("i1\ni2\n\n\ni7\ni8\n"), 0o644)
	if g := track(); !g.Touched || !g.Gone {
		t.Fatalf("deleted: %+v", g)
	}
}

func TestPickSwitchesSession(t *testing.T) {
	e := setup(t)
	other := filepath.Join(e.p.Root, "other.tex")
	os.WriteFile(other, []byte("\\documentclass{article}\\begin{document}Other\\end{document}\n"), 0o644)
	var got string
	sw := func(path string) (*session.Session, error) {
		got = path
		np, err := project.Open(path)
		if err != nil {
			return nil, err
		}
		return session.New(np, okBuilder{}, synctex.Bridge{}, ""), nil
	}
	ts := httptest.NewServer(New(e.s, synctex.Bridge{}, token, Options{Switch: sw}))
	defer ts.Close()
	old := pickFile
	defer func() { pickFile = old }()

	post := func() string {
		req, _ := http.NewRequest("POST", ts.URL+"/pick", strings.NewReader("{}"))
		req.Header.Set("X-Texview-Token", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return fmt.Sprintf("%d %s", resp.StatusCode, b)
	}
	pickFile = func(context.Context, string) (string, error) { return "", nil }
	if r := post(); !strings.Contains(r, `"cancelled":true`) || got != "" {
		t.Fatalf("cancel: %s (switched to %q)", r, got)
	}

	// An open stream ends on a switch; the next one reports the new session.
	req, _ := http.NewRequest("GET", ts.URL+"/events", nil)
	req.Header.Set("X-Texview-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { io.Copy(io.Discard, resp.Body); close(ended) }()

	pickFile = func(context.Context, string) (string, error) { return other, nil }
	if r := post(); !strings.HasPrefix(r, "200") || got != other {
		t.Fatalf("pick: %s (switched to %q)", r, got)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("old event stream still open after the switch")
	}
	resp.Body.Close()
	req, _ = http.NewRequest("GET", ts.URL+"/events", nil)
	req.Header.Set("X-Texview-Token", token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	br.ReadString('\n')
	if l, _ := br.ReadString('\n'); !strings.Contains(l, `"gen":1`) {
		t.Fatalf("new stream: %q", l)
	}
}

func TestLinkIsReusable(t *testing.T) {
	e := setup(t)
	r := e.post(t, "/link", map[string]any{})
	var d struct{ URL string }
	json.NewDecoder(r.Body).Decode(&d)
	i := strings.Index(d.URL, "/open?t=")
	if r.StatusCode != 200 || i < 0 {
		t.Fatalf("link: %d %q", r.StatusCode, d.URL)
	}
	path := d.URL[i:]
	// A browser that never had the start token signs in with the link...
	if r := e.do(t, "GET", path, "", nil); r.StatusCode != http.StatusFound || !strings.Contains(r.Header.Get("Set-Cookie"), "texview_") {
		t.Fatalf("first use: %d %q", r.StatusCode, r.Header.Get("Set-Cookie"))
	}
	// ...and again (another browser, or the same one later).
	if r := e.do(t, "GET", path, "", nil); r.StatusCode != http.StatusFound {
		t.Fatalf("second use: %d", r.StatusCode)
	}
	// The start token still works for its own first browser.
	if r := e.do(t, "GET", "/open?t="+token, "", nil); r.StatusCode != http.StatusFound {
		t.Fatalf("start token: %d", r.StatusCode)
	}
	// Without the cookie or token header, no link is handed out.
	if r := e.do(t, "POST", "/link", "{}", nil); r.StatusCode != 403 {
		t.Fatalf("unauthorized link: %d", r.StatusCode)
	}
}

func TestBrowserOpensDefaultBrowser(t *testing.T) {
	e := setup(t)
	var got string
	old := openURL
	openURL = func(_ context.Context, u string) error { got = u; return nil }
	defer func() { openURL = old }()
	if r := e.post(t, "/browser", map[string]any{}); r.StatusCode != 200 || !strings.Contains(got, "/open?t=") {
		t.Fatalf("browser: %d, opened %q", r.StatusCode, got)
	}
}

// openPage connects a viewer page (an /events stream) and returns its id
// and a reader of its events.
func openPage(t *testing.T, url string) (string, *bufio.Reader, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", url+"/events", nil)
	req.Header.Set("X-Texview-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(resp.Body)
	br.ReadString('\n') // event: session
	data, _ := br.ReadString('\n')
	var d struct{ Page string }
	json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(data), "data: ")), &d)
	return d.Page, br, func() { cancel(); resp.Body.Close() }
}

func getStatus(t *testing.T, e *env) status {
	t.Helper()
	var st status
	json.NewDecoder(e.do(t, "GET", "/status", "", auth).Body).Decode(&st)
	return st
}

func TestPagesStatusUnappliedAndFlash(t *testing.T) {
	e := setup(t)
	if st := getStatus(t, e); st.Pages != 0 || st.IdleSeconds <= 0 {
		t.Fatalf("no page yet: %+v", st)
	}
	id, br, closePage := openPage(t, e.ts.URL)
	if id == "" {
		t.Fatal("no page id in the session event")
	}
	if st := getStatus(t, e); st.Pages != 1 || st.Unapplied != 0 || st.IdleSeconds != 0 {
		t.Fatalf("one page: %+v", st)
	}
	if r := e.post(t, "/unapplied", map[string]any{"page": id, "dirty": true}); r.StatusCode != 200 {
		t.Fatalf("unapplied: %d", r.StatusCode)
	}
	if st := getStatus(t, e); st.Unapplied != 1 {
		t.Fatalf("dirty page: %+v", st)
	}
	var d struct{ Flashed int }
	json.NewDecoder(e.post(t, "/flash-apply", map[string]any{}).Body).Decode(&d)
	if d.Flashed != 1 {
		t.Fatalf("flashed %d pages", d.Flashed)
	}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatal("no flashApply event")
		}
		if strings.HasPrefix(l, "event: flashApply") {
			break
		}
	}
	closePage()
	deadline := time.Now().Add(2 * time.Second)
	for getStatus(t, e).Pages != 0 {
		if time.Now().After(deadline) {
			t.Fatal("page still counted after it closed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r := e.post(t, "/unapplied", map[string]any{"page": id, "dirty": false}); r.StatusCode != 404 {
		t.Fatalf("closed page: %d", r.StatusCode)
	}
}

func TestIdleExit(t *testing.T) {
	ps := newPages(30 * time.Millisecond)
	idled := make(chan struct{})
	go ps.watchIdle(10*time.Millisecond, func() { close(idled) })
	select {
	case <-idled:
	case <-time.After(2 * time.Second):
		t.Fatal("no idle exit with no page connected")
	}

	// A connected page keeps it alive; so does a limit of 0.
	ps = newPages(30 * time.Millisecond)
	id, _ := ps.add()
	time.Sleep(60 * time.Millisecond)
	if ps.idledOut() {
		t.Fatal("idled out with a page connected")
	}
	ps.remove(id)
	ps.setLimit(0)
	time.Sleep(60 * time.Millisecond)
	if ps.idledOut() {
		t.Fatal("idled out with no limit")
	}
}

func TestSavePDF(t *testing.T) {
	e := setup(t)
	dest := filepath.Join(t.TempDir(), "out")
	var asked [2]string
	old := savePath
	defer func() { savePath = old }()
	savePath = func(_ context.Context, dir, name string) (string, error) {
		asked = [2]string{dir, name}
		return dest, nil // no extension: .pdf is added
	}
	r := e.post(t, "/save-pdf", map[string]any{})
	if r.StatusCode != 200 || asked != [2]string{e.p.Root, "main.pdf"} {
		t.Fatalf("save: %d, asked %q", r.StatusCode, asked)
	}
	if b, err := os.ReadFile(dest + ".pdf"); err != nil || string(b) != "%PDF-test" {
		t.Fatalf("saved %q, %v", b, err)
	}
	savePath = func(context.Context, string, string) (string, error) { return "", nil }
	if b := body(t, e.post(t, "/save-pdf", map[string]any{})); !strings.Contains(b, "cancelled") {
		t.Fatalf("cancel: %s", b)
	}
}

func TestSwitchRoute(t *testing.T) {
	e := setup(t)
	other := filepath.Join(e.p.Root, "other.tex")
	os.WriteFile(other, []byte("\\documentclass{article}\\begin{document}Other\\end{document}\n"), 0o644)
	sw := func(path string) (*session.Session, error) {
		np, err := project.Open(path)
		if err != nil {
			return nil, err
		}
		return session.New(np, okBuilder{}, synctex.Bridge{}, ""), nil
	}
	ts := httptest.NewServer(New(e.s, synctex.Bridge{}, token, Options{Switch: sw}))
	defer ts.Close()
	post := func(route, body string) (int, string) {
		req, _ := http.NewRequest("POST", ts.URL+route, strings.NewReader(body))
		req.Header.Set("X-Texview-Token", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	js, _ := json.Marshal(map[string]string{"main": other})

	// Refused while a page holds unapplied edits.
	id, _, closePage := openPage(t, ts.URL)
	post("/unapplied", fmt.Sprintf(`{"page":%q,"dirty":true}`, id))
	if code, b := post("/switch", string(js)); code != http.StatusConflict {
		t.Fatalf("dirty page: %d %s", code, b)
	}
	closePage()
	time.Sleep(100 * time.Millisecond)

	if code, b := post("/switch", `{"main":"notes.txt"}`); code != http.StatusBadRequest {
		t.Fatalf("bad path: %d %s", code, b)
	}
	if code, b := post("/switch", string(js)); code != 200 || !strings.Contains(b, "other.tex") {
		t.Fatalf("switch: %d %s", code, b)
	}
}

// readEvent reads events until one of the given type and returns its data.
func readEvent(t *testing.T, br *bufio.Reader, typ string) string {
	t.Helper()
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("no %s event: %v", typ, err)
		}
		if strings.TrimSpace(l) == "event: "+typ {
			d, _ := br.ReadString('\n')
			return strings.TrimPrefix(strings.TrimSpace(d), "data: ")
		}
	}
}

// The folder button in one window must not drop another window's unapplied
// edits: the dialog is refused (before it opens, and again after it closes)
// and the other window's Apply flashes.
func TestPickWaitsForOtherWindows(t *testing.T) {
	e := setup(t)
	other := filepath.Join(e.p.Root, "other.tex")
	os.WriteFile(other, []byte("\\documentclass{article}\\begin{document}Other\\end{document}\n"), 0o644)
	switched := false
	sw := func(path string) (*session.Session, error) {
		switched = true
		np, err := project.Open(path)
		if err != nil {
			return nil, err
		}
		return session.New(np, okBuilder{}, synctex.Bridge{}, ""), nil
	}
	ts := httptest.NewServer(New(e.s, synctex.Bridge{}, token, Options{Switch: sw}))
	defer ts.Close()
	post := func(route, body string) (int, string) {
		req, _ := http.NewRequest("POST", ts.URL+route, strings.NewReader(body))
		req.Header.Set("X-Texview-Token", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	old := pickFile
	defer func() { pickFile = old }()
	dialogs := 0
	pickFile = func(context.Context, string) (string, error) { dialogs++; return other, nil }

	_, brA, closeA := openPage(t, ts.URL)
	defer closeA()
	idB, brB, closeB := openPage(t, ts.URL)
	defer closeB()
	post("/unapplied", fmt.Sprintf(`{"page":%q,"dirty":true}`, idB))
	for readEvent(t, brA, "othersUnapplied") != `{"n":1}` {
	}

	if code, b := post("/pick", "{}"); code != http.StatusConflict || !strings.Contains(b, "another window") {
		t.Fatalf("pick with a dirty window: %d %s", code, b)
	}
	if dialogs != 0 || switched {
		t.Fatalf("dialog opened %d times, switched %v", dialogs, switched)
	}
	readEvent(t, brB, "flashApply")

	// Edits made while the dialog is open also stop the switch.
	post("/unapplied", fmt.Sprintf(`{"page":%q,"dirty":false}`, idB))
	pickFile = func(context.Context, string) (string, error) {
		dialogs++
		post("/unapplied", fmt.Sprintf(`{"page":%q,"dirty":true}`, idB))
		return other, nil
	}
	if code, _ := post("/pick", "{}"); code != http.StatusConflict || dialogs != 1 || switched {
		t.Fatalf("dirty during dialog: %d, dialogs %d, switched %v", code, dialogs, switched)
	}

	post("/unapplied", fmt.Sprintf(`{"page":%q,"dirty":false}`, idB))
	pickFile = func(context.Context, string) (string, error) { return other, nil }
	if code, b := post("/pick", "{}"); code != 200 || !switched {
		t.Fatalf("clean pick: %d %s", code, b)
	}
}
