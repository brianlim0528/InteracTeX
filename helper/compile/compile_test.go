package compile

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/project"
)

// TestMain lets the test binary act as a fake LaTeX engine (helper-process
// pattern): with TEXVIEW_FAKE_ENGINE set it never runs the tests.
func TestMain(m *testing.M) {
	switch os.Getenv("TEXVIEW_FAKE_ENGINE") {
	case "sleep":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "tree":
		// Spawn a grandchild that writes a heartbeat file, then sleep.
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "TEXVIEW_FAKE_ENGINE=heartbeat")
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "heartbeat":
		hb := os.Getenv("TEXVIEW_HEARTBEAT")
		for i := 0; i < 600; i++ {
			os.WriteFile(hb, []byte(time.Now().String()), 0o644)
			time.Sleep(100 * time.Millisecond)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testProject(t *testing.T) project.Project {
	t.Helper()
	root := filepath.Join(t.TempDir(), "my paper")
	if err := os.MkdirAll(filepath.Join(root, "chap"), 0o755); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(root, "main.tex")
	if err := os.WriteFile(main, []byte("\\documentclass{article}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return project.Project{Root: root, Main: main}
}

func TestParseLogFileLine(t *testing.T) {
	p := testProject(t)
	log := []byte("This is pdfTeX\n(./main.tex\n" +
		"./chap/intro.tex:12: Undefined control sequence.\n" +
		"l.12 \\foo\n" +
		"./main.tex:3: LaTeX Error: File `nope.sty' not found.\n")
	got := ParseLog(log, p)
	want := []Problem{
		{File: "chap/intro.tex", Line: 12, Msg: "Undefined control sequence."},
		{File: "main.tex", Line: 3, Msg: "LaTeX Error: File `nope.sty' not found."},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("problem %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseLogAbsoluteAndOutside(t *testing.T) {
	p := testProject(t)
	abs := filepath.ToSlash(filepath.Join(p.Root, "chap", "intro.tex"))
	outside := filepath.ToSlash(filepath.Join(filepath.Dir(p.Root), "texmf", "foo.sty"))
	log := []byte(abs + ":7: Missing $ inserted.\n" +
		outside + ":99: Bad thing.\n")
	got := ParseLog(log, p)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0] != (Problem{File: "chap/intro.tex", Line: 7, Msg: "Missing $ inserted."}) {
		t.Errorf("abs: %+v", got[0])
	}
	if got[1].File != "" || got[1].Line != 99 || !strings.Contains(got[1].Msg, "foo.sty") {
		t.Errorf("outside file should have empty File and path in Msg: %+v", got[1])
	}
}

func TestParseLogBang(t *testing.T) {
	p := testProject(t)
	log := []byte("(./main.tex\n! Undefined control sequence.\nl.5 \\undefinedmacro\n                   here\n")
	got := ParseLog(log, p)
	if len(got) != 1 || got[0] != (Problem{File: "main.tex", Line: 5, Msg: "Undefined control sequence."}) {
		t.Fatalf("got %+v", got)
	}
}

func TestNeedsRerun(t *testing.T) {
	cases := map[string]bool{
		"LaTeX Warning: Label(s) may have changed. Rerun to get cross-references right.": true,
		"Package biblatex Warning: Please rerun LaTeX.":                                  true,
		"Output written on main.pdf (1 page).":                                           false,
		"Package biblatex Warning: Please (re)run Biber on the file:":                    false,
	}
	for log, want := range cases {
		if got := NeedsRerun([]byte(log)); got != want {
			t.Errorf("NeedsRerun(%q) = %v, want %v", log, got, want)
		}
	}
}

func TestNeedsBib(t *testing.T) {
	dir := t.TempDir()
	w := func(name, s string, age time.Duration) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := time.Now().Add(-age)
		os.Chtimes(path, mt, mt)
	}
	if got := NeedsBib(dir, "main"); got != "" {
		t.Fatalf("no aux: got %q", got)
	}
	w("main.aux", "\\relax\n\\citation{x}\n\\bibdata{refs}\n", 0)
	if got := NeedsBib(dir, "main"); got != "bibtex" {
		t.Fatalf("aux with bibdata, no bbl: got %q", got)
	}
	w("refs.bib", "@book{x}", time.Hour)
	w("main.bbl", "bbl", time.Minute)
	if got := NeedsBib(dir, "main"); got != "" {
		t.Fatalf("fresh bbl: got %q", got)
	}
	w("refs.bib", "@book{x, title={y}}", 0)
	if got := NeedsBib(dir, "main"); got != "bibtex" {
		t.Fatalf("bib newer than bbl: got %q", got)
	}
	w("main.bcf", "<bcf/>", 0)
	if got := NeedsBib(dir, "main"); got != "biber" {
		t.Fatalf("bcf present: got %q", got)
	}
}

func TestNoLatex(t *testing.T) {
	p := testProject(t)
	r := Runner{LookPath: func(string) (string, error) { return "", errors.New("not found") }}
	res := r.Build(context.Background(), p, "pdflatex")
	if !res.NoLatex || res.OK {
		t.Fatalf("got %+v, want NoLatex and !OK", res)
	}
}

func fakeEngine(t *testing.T, mode string) Runner {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEXVIEW_FAKE_ENGINE", mode)
	return Runner{
		LookPath: func(string) (string, error) { return self, nil },
		Timeout:  time.Second,
	}
}

func TestTimeout(t *testing.T) {
	p := testProject(t)
	pdf := filepath.Join(p.Root, "main.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := fakeEngine(t, "sleep")
	start := time.Now()
	res := r.Build(context.Background(), p, "pdflatex")
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("Build took %v, timeout not enforced", d)
	}
	if res.OK {
		t.Fatalf("timed-out build reported OK: %+v", res)
	}
	found := false
	for _, pr := range res.Problems {
		if strings.Contains(pr.Msg, "timed out") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no timed-out problem: %+v", res.Problems)
	}
	if b, _ := os.ReadFile(pdf); string(b) != "%PDF-old" {
		t.Fatalf("previous PDF changed: %q", b)
	}
}

func TestTimeoutKillsProcessTree(t *testing.T) {
	p := testProject(t)
	hb := filepath.Join(t.TempDir(), "heartbeat")
	t.Setenv("TEXVIEW_HEARTBEAT", hb)
	r := fakeEngine(t, "tree")
	r.Timeout = 2 * time.Second
	res := r.Build(context.Background(), p, "pdflatex")
	if res.OK {
		t.Fatalf("timed-out build reported OK")
	}
	if _, err := os.Stat(hb); err != nil {
		t.Fatalf("grandchild never started: %v", err)
	}
	time.Sleep(time.Second)
	before, _ := os.ReadFile(hb)
	time.Sleep(700 * time.Millisecond)
	after, _ := os.ReadFile(hb)
	if string(before) != string(after) {
		t.Fatalf("grandchild still running after timeout (heartbeat advancing)")
	}
}

func TestCancelStopsBuild(t *testing.T) {
	p := testProject(t)
	r := fakeEngine(t, "sleep")
	r.Timeout = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	res := r.Build(ctx, p, "pdflatex")
	if time.Since(start) > 15*time.Second || res.OK {
		t.Fatalf("cancel not honoured: %+v after %v", res, time.Since(start))
	}
}

func TestInstalled(t *testing.T) {
	r := Runner{LookPath: func(name string) (string, error) {
		if name == "xelatex" {
			return "", errors.New("not found")
		}
		return "/bin/" + name, nil
	}}
	if got := r.Installed(); len(got) != 2 || got[0] != "pdflatex" || got[1] != "lualatex" {
		t.Fatalf("Installed = %v", got)
	}
}
