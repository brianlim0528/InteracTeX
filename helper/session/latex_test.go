//go:build latex

package session

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/compile"
	"github.com/brianlim0528/InteracTeX/helper/project"
	"github.com/brianlim0528/InteracTeX/helper/synctex"
)

// TestRealIncludedChange runs the real engine and synctex on testdata/multi
// (in a path with a space): editing chap/intro.tex yields boxes for it.
func TestRealIncludedChange(t *testing.T) {
	src := filepath.Join("..", "..", "testdata", "multi")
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
	s := New(p, compile.Runner{}, synctex.Bridge{}, "")
	ev, unsub := s.Subscribe()
	defer unsub()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	wait := func(pred func(Event) bool) Event {
		t.Helper()
		deadline := time.After(60 * time.Second)
		for {
			select {
			case e := <-ev:
				if pred(e) {
					return e
				}
			case <-deadline:
				t.Fatal("timed out")
			}
		}
	}
	if e := wait(func(e Event) bool { return e.Type == "build" }); !e.Data.(BuildData).OK {
		t.Fatalf("first build failed: %+v", e.Data)
	}
	intro := filepath.Join(dst, "chap", "intro.tex")
	b, _ := os.ReadFile(intro)
	b = []byte(strings.Replace(string(b), "quick brown fox", "slow red fox", 1))
	if err := os.WriteFile(intro, b, 0o644); err != nil {
		t.Fatal(err)
	}
	e := wait(func(e Event) bool { return e.Type == "changes" })
	cd := e.Data.(ChangesData)
	if cd.File != "chap/intro.tex" || len(cd.Boxes) == 0 || cd.Boxes[0].Page != 1 {
		t.Fatalf("changes = %+v", cd)
	}
	// Reverse search goes through the kept snapshot, outside the project dir.
	pdf, _ := s.PDF()
	if filepath.Dir(pdf) == p.Root {
		t.Fatalf("PDF() = %q, want a kept copy", pdf)
	}
	bx := cd.Boxes[0]
	rel, line, err := synctex.Bridge{}.Reverse(context.Background(), p, pdf, bx.Page, bx.X+bx.W/2, bx.Y+bx.H/2)
	if err != nil || rel != "chap/intro.tex" || line < 3 || line > 5 {
		t.Fatalf("Reverse via snapshot = %q:%d %v", rel, line, err)
	}
}
