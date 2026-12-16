package project

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOpenFollowsRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my paper")
	write(t, filepath.Join(dir, "main.tex"), "\\documentclass{article}\n")
	write(t, filepath.Join(dir, "chap", "a.tex"), "% !TEX root = ../main.tex\nhello\n")
	p, err := Open(filepath.Join(dir, "chap", "a.tex"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p.Main) != "main.tex" {
		t.Fatalf("Main = %q", p.Main)
	}
	if !filepath.IsAbs(p.Main) || !filepath.IsAbs(p.Root) {
		t.Fatalf("not absolute: %q %q", p.Main, p.Root)
	}
	if filepath.Base(p.Root) != "my paper" {
		t.Fatalf("Root = %q", p.Root)
	}
}

func TestOpenNoMagicAndLimits(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "x.tex"), "plain\n")
	p, err := Open(filepath.Join(dir, "x.tex"))
	if err != nil || filepath.Base(p.Main) != "x.tex" {
		t.Fatalf("%v %v", p, err)
	}
	// magic after line 20 is ignored
	write(t, filepath.Join(dir, "late.tex"), strings.Repeat("x\n", 20)+"% !TEX root = nope.tex\n")
	p, err = Open(filepath.Join(dir, "late.tex"))
	if err != nil || filepath.Base(p.Main) != "late.tex" {
		t.Fatalf("%v %v", p, err)
	}
	// missing root target is an error
	write(t, filepath.Join(dir, "bad.tex"), "% !TEX root = missing.tex\n")
	if _, err = Open(filepath.Join(dir, "bad.tex")); err == nil {
		t.Fatal("expected error for missing root")
	}
	// one hop only: b -> a, a has its own root magic which is not followed
	write(t, filepath.Join(dir, "a.tex"), "% !TEX root = c.tex\n")
	write(t, filepath.Join(dir, "b.tex"), "% !TEX root = a.tex\n")
	p, err = Open(filepath.Join(dir, "b.tex"))
	if err != nil || filepath.Base(p.Main) != "a.tex" {
		t.Fatalf("%v %v", p, err)
	}
}

func TestRelNormalizes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "my paper")
	p := Project{Root: root, Main: filepath.Join(root, "main.tex")}
	inputs := []string{"./chap/intro.tex", "chap/intro.tex", filepath.Join(root, "chap", "intro.tex")}
	if runtime.GOOS == "windows" {
		inputs = append(inputs, `chap\intro.tex`, strings.ToUpper(filepath.Join(root, "chap", "intro.tex")))
		// a Windows literal path, relative to a literal root
		w := Project{Root: `C:\Users\x\OneDrive\my paper`}
		got, err := w.Rel(`C:\Users\x\OneDrive\my paper\chap\intro.tex`)
		if err != nil || got != "chap/intro.tex" {
			t.Fatalf("windows literal: %q %v", got, err)
		}
	}
	for _, in := range inputs {
		got, err := p.Rel(in)
		if err != nil || got != "chap/intro.tex" && !strings.EqualFold(got, "chap/intro.tex") {
			t.Errorf("Rel(%q) = %q, %v", in, got, err)
		}
	}
}

func TestRelOutside(t *testing.T) {
	root := filepath.Join(t.TempDir(), "my paper")
	p := Project{Root: root}
	for _, in := range []string{"../secret.tex", filepath.Join(filepath.Dir(root), "secret.tex"), root + "-sibling" + string(filepath.Separator) + "a.tex"} {
		if _, err := p.Rel(in); !errors.Is(err, ErrOutside) {
			t.Errorf("Rel(%q) err = %v", in, err)
		}
	}
}

func TestAbs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "my paper")
	p := Project{Root: root}
	got, err := p.Abs("chap/intro.tex")
	if err != nil || got != filepath.Join(root, "chap", "intro.tex") {
		t.Fatalf("%q %v", got, err)
	}
	for _, in := range []string{"../x.tex", "chap/../../x.tex"} {
		if _, err := p.Abs(in); !errors.Is(err, ErrOutside) {
			t.Errorf("Abs(%q) err = %v", in, err)
		}
	}
}

func TestEngineFromMagic(t *testing.T) {
	cases := []struct{ src, want string }{
		{"", ""},
		{"\\documentclass{article}\n", ""},
		{"% !TEX program = xelatex\n", "xelatex"},
		{"%!TeX TS-program = lualatex\n", "lualatex"},
		{"% !TEX program = XeLaTeX\n", "xelatex"},
		{"% !TEX program = pdflatex\r\n", "pdflatex"},
		{"% !TEX program = foo\n", ""},
		{strings.Repeat("x\n", 20) + "% !TEX program = xelatex\n", ""},
		{"% !TEX program = foo\n% !TEX program = xelatex\n", "xelatex"},
	}
	for _, c := range cases {
		if got := EngineFromMagic([]byte(c.src)); got != c.want {
			t.Errorf("EngineFromMagic(%q) = %q, want %q", c.src, got, c.want)
		}
	}
}

func TestChooseEngine(t *testing.T) {
	cases := []struct{ o, m, s, want string }{
		{"", "", "", "pdflatex"},
		{"lualatex", "xelatex", "pdflatex", "lualatex"},
		{"bad", "xelatex", "", "xelatex"},
		{"", "bad", "lualatex", "lualatex"},
		{"", "", "bad", "pdflatex"},
		{"XeLaTeX", "", "", "pdflatex"},
	}
	for _, c := range cases {
		if got := ChooseEngine(c.o, c.m, c.s); got != c.want {
			t.Errorf("ChooseEngine(%q,%q,%q) = %q, want %q", c.o, c.m, c.s, got, c.want)
		}
	}
}

// TestMagicBOMAndTrailingSpace: a UTF-8 BOM on line 1 (Windows editors add
// one) and trailing whitespace (spaces, tabs, a no-break space) do not hide
// the magic comments.
func TestMagicBOMAndTrailingSpace(t *testing.T) {
	const bom = "\uFEFF"
	cases := []struct{ src, want string }{
		{bom + "% !TEX program = xelatex\n", "xelatex"},
		{bom + "% !TEX program = lualatex \t\r\n", "lualatex"},
		{"% !TEX program = xelatex\u00a0\n", "xelatex"},
	}
	for _, c := range cases {
		if got := EngineFromMagic([]byte(c.src)); got != c.want {
			t.Errorf("EngineFromMagic(%q) = %q, want %q", c.src, got, c.want)
		}
	}

	dir := t.TempDir()
	write(t, filepath.Join(dir, "main.tex"), "\\documentclass{article}\n")
	write(t, filepath.Join(dir, "chap", "a.tex"), bom+"% !TEX root = ../main.tex \t\u00a0\r\nhello\n")
	p, err := Open(filepath.Join(dir, "chap", "a.tex"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p.Main) != "main.tex" {
		t.Fatalf("Main = %q, want main.tex", p.Main)
	}
}
