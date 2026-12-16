//go:build latex

package synctex

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/brianlim0528/InteracTeX/helper/compile"
	"github.com/brianlim0528/InteracTeX/helper/edit"
	"github.com/brianlim0528/InteracTeX/helper/project"
)

func copyFixture(t *testing.T, name string) project.Project {
	t.Helper()
	src := filepath.Join("..", "..", "testdata", name)
	dst := filepath.Join(t.TempDir(), "my paper")
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := project.Open(filepath.Join(dst, "main.tex"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRoundTripMulti(t *testing.T) {
	p := copyFixture(t, "multi")
	res := compile.Runner{}.Build(context.Background(), p, "pdflatex")
	if !res.OK {
		t.Fatalf("build failed: %+v", res)
	}
	const line = 4 // "The quick brown fox ..." in chap/intro.tex
	b := Bridge{}
	boxes, err := b.Forward(context.Background(), p, res.PDF, "chap/intro.tex", edit.LineRange{Start: line, End: line})
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) == 0 {
		t.Fatal("no boxes")
	}
	bx := boxes[0]
	rel, got, err := b.Reverse(context.Background(), p, res.PDF, bx.Page, bx.X+bx.W/2, bx.Y+bx.H/2)
	if err != nil {
		t.Fatal(err)
	}
	if rel != "chap/intro.tex" || got < line-1 || got > line+1 {
		t.Fatalf("Reverse = %q:%d, want chap/intro.tex:%d±1 (box %+v)", rel, got, line, bx)
	}
}
