//go:build latex

package compile

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/brianlim0528/InteracTeX/helper/project"
)

// copyFixture copies ../../testdata/<name> into a temp dir whose path has a
// space, and opens it as a project.
func copyFixture(t *testing.T, name string) project.Project {
	t.Helper()
	src := filepath.Join("..", "..", "testdata", name)
	dst := filepath.Join(t.TempDir(), "my paper")
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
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

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected %s: %v", path, err)
	}
}

func TestBuildBasic(t *testing.T) {
	p := copyFixture(t, "basic")
	res := Runner{}.Build(context.Background(), p, "pdflatex")
	if !res.OK {
		t.Fatalf("build failed: %+v", res)
	}
	if res.PDF != filepath.Join(p.Root, "main.pdf") {
		t.Errorf("PDF = %q", res.PDF)
	}
	mustExist(t, res.PDF)
	mustExist(t, filepath.Join(p.Root, "main.synctex.gz"))
	if res.Engine != "pdflatex" {
		t.Errorf("Engine = %q", res.Engine)
	}
}

func TestBuildBib(t *testing.T) {
	p := copyFixture(t, "bib")
	res := Runner{}.Build(context.Background(), p, "pdflatex")
	if !res.OK {
		t.Fatalf("build failed: %+v", res)
	}
	log, err := os.ReadFile(filepath.Join(p.Root, "main.log"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`Citation .* undefined`).Match(log) {
		t.Fatalf("citation unresolved in final log")
	}
	mustExist(t, filepath.Join(p.Root, "main.bbl"))
}

func TestBuildBroken(t *testing.T) {
	p := copyFixture(t, "broken")
	res := Runner{}.Build(context.Background(), p, "pdflatex")
	if res.OK {
		t.Fatalf("broken build reported OK")
	}
	for _, pr := range res.Problems {
		if pr.File == "main.tex" && pr.Line == 5 {
			return
		}
	}
	t.Fatalf("no problem at main.tex:5: %+v", res.Problems)
}

func TestBuildMulti(t *testing.T) {
	p := copyFixture(t, "multi")
	res := Runner{}.Build(context.Background(), p, "pdflatex")
	if !res.OK {
		t.Fatalf("build failed: %+v", res)
	}
	mustExist(t, res.PDF)
}

func TestBuildEngines(t *testing.T) {
	for _, eng := range []string{"xelatex", "lualatex"} {
		t.Run(eng, func(t *testing.T) {
			p := copyFixture(t, "basic")
			res := Runner{}.Build(context.Background(), p, eng)
			if !res.OK {
				t.Fatalf("build failed: %+v", res)
			}
			mustExist(t, res.PDF)
			mustExist(t, filepath.Join(p.Root, "main.synctex.gz"))
			if res.Engine != eng {
				t.Errorf("Engine = %q", res.Engine)
			}
		})
	}
}

// With OutDir, everything the build writes lands there and the project
// folder gets nothing new: also with \include'd chapters and a bibliography.
func TestBuildOutDir(t *testing.T) {
	for _, fixture := range []string{"multi", "bib"} {
		t.Run(fixture, func(t *testing.T) {
			p := copyFixture(t, fixture)
			before := listFiles(t, p.Root)
			out := filepath.Join(t.TempDir(), "build")
			res := Runner{OutDir: out}.Build(context.Background(), p, "pdflatex")
			if !res.OK {
				t.Fatalf("build failed: %+v", res)
			}
			if res.PDF != filepath.Join(out, "main.pdf") {
				t.Errorf("PDF = %q", res.PDF)
			}
			mustExist(t, res.PDF)
			mustExist(t, filepath.Join(out, "main.synctex.gz"))
			if after := listFiles(t, p.Root); len(after) != len(before) {
				t.Errorf("project folder changed: %v -> %v", before, after)
			}
			if fixture == "bib" {
				mustExist(t, filepath.Join(out, "main.bbl"))
				log, _ := os.ReadFile(filepath.Join(out, "main.log"))
				if regexp.MustCompile(`Citation .* undefined`).Match(log) {
					t.Fatalf("citation unresolved in final log")
				}
			}
		})
	}
}

func listFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			out = append(out, rel)
		}
		return nil
	})
	return out
}
