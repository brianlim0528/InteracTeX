package project

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestInputs(t *testing.T) {
	root := t.TempDir()
	write := func(rel, s string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	write("main.tex", "\\input{chap/a}\n% \\input{chap/old}\n\\include{chap/b.tex}\n\\input{missing}\n\\import{parts/}{c}\n100\\% \\input{chap/a}\n")
	write("chap/a.tex", "\\input{chap/d}\n")
	write("chap/b.tex", "")
	write("chap/d.tex", "")
	write("chap/old.tex", "")
	write("parts/c.tex", "\\subimport{sub/}{e}\n")
	write("parts/sub/e.tex", "")
	write("backup.tex", "")
	p := Project{Root: root, Main: filepath.Join(root, "main.tex")}
	got := p.Inputs()
	want := []string{"main.tex", "chap/a.tex", "chap/b.tex", "parts/c.tex", "chap/d.tex", "parts/sub/e.tex"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inputs = %q, want %q", got, want)
	}
}
