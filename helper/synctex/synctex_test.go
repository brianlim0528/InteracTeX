package synctex

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/brianlim0528/InteracTeX/helper/edit"
	"github.com/brianlim0528/InteracTeX/helper/project"
)

const viewOut = `This is SyncTeX command line utility, version 1.5
SyncTeX result begin
Output:C:\Users\x\my paper\main.pdf
Page:1
x:165.870209
y:223.307495
h:133.768356
v:225.244675
W:343.711060
H:8.855677
before:
offset:-1
middle:
after:
Output:C:\Users\x\my paper\main.pdf
Page:2
x:10
y:20
h:72.0
v:100.0
W:200.0
H:10.0
before:
offset:-1
middle:
after:
SyncTeX result end
`

const editOut = "This is SyncTeX command line utility, version 1.5\r\n" +
	"SyncTeX result begin\r\n" +
	"Output:main.pdf\r\n" +
	"Input:./chap/intro.tex\r\n" +
	"Line:7\r\n" +
	"Column:-1\r\n" +
	"Offset:0\r\n" +
	"Context:\r\n" +
	"SyncTeX result end\r\n"

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestParseView(t *testing.T) {
	boxes := parseView([]byte(viewOut))
	if len(boxes) != 2 {
		t.Fatalf("got %d boxes: %+v", len(boxes), boxes)
	}
	b := boxes[0]
	if b.Page != 1 || !near(b.X, 133.768356) || !near(b.Y, 225.244675-8.855677) ||
		!near(b.W, 343.711060) || !near(b.H, 8.855677) {
		t.Errorf("box 0 = %+v", b)
	}
	if boxes[1] != (Box{Page: 2, X: 72, Y: 90, W: 200, H: 10}) {
		t.Errorf("box 1 = %+v", boxes[1])
	}
}

func TestParseEdit(t *testing.T) {
	in, line := parseEdit([]byte(editOut))
	if in != "./chap/intro.tex" || line != 7 {
		t.Fatalf("got %q, %d", in, line)
	}
	if in, line := parseEdit([]byte("SyncTeX result begin\nSyncTeX result end\n")); in != "" || line != 0 {
		t.Fatalf("empty result: got %q, %d", in, line)
	}
}

func testProject(t *testing.T) project.Project {
	t.Helper()
	root := filepath.Join(t.TempDir(), "my paper")
	os.MkdirAll(filepath.Join(root, "chap"), 0o755)
	main := filepath.Join(root, "main.tex")
	os.WriteFile(main, []byte("x\n"), 0o644)
	return project.Project{Root: root, Main: main}
}

func TestReverseNormalizesPath(t *testing.T) {
	p := testProject(t)
	abs := filepath.Join(p.Root, "chap", "intro.tex")
	inputs := []string{"./chap/intro.tex", abs, filepath.ToSlash(abs)}
	if runtime.GOOS == "windows" {
		inputs = append(inputs, "chap\\intro.tex") // backslash is a separator only on Windows
	}
	for _, input := range inputs {
		var gotArgv []string
		b := Bridge{Run: func(ctx context.Context, argv []string, dir string) ([]byte, error) {
			gotArgv = argv
			if dir != p.Root {
				t.Errorf("dir = %q", dir)
			}
			return []byte("SyncTeX result begin\nInput:" + input + "\nLine:7\nSyncTeX result end\n"), nil
		}}
		rel, line, err := b.Reverse(context.Background(), p, filepath.Join(p.Root, "main.pdf"), 2, 100.5, 200.25)
		if err != nil || rel != "chap/intro.tex" || line != 7 {
			t.Errorf("input %q: got %q %d %v", input, rel, line, err)
		}
		want := "edit -o 2:100.5:200.25:" + filepath.Join(p.Root, "main.pdf")
		if strings.Join(gotArgv[1:], " ") != want || gotArgv[0] != "synctex" {
			t.Errorf("argv = %q", gotArgv)
		}
	}
}

func TestReverseOutside(t *testing.T) {
	p := testProject(t)
	b := Bridge{Run: func(context.Context, []string, string) ([]byte, error) {
		return []byte("Input:" + filepath.Join(filepath.Dir(p.Root), "evil.tex") + "\nLine:3\n"), nil
	}}
	if _, _, err := b.Reverse(context.Background(), p, "x.pdf", 1, 1, 1); err == nil {
		t.Fatal("expected error for input outside the project")
	}
}

func TestForwardMergesAndSamples(t *testing.T) {
	p := testProject(t)
	var calls []string
	b := Bridge{Bin: "mysynctex", Run: func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		if argv[0] != "mysynctex" || argv[1] != "view" || argv[2] != "-i" || argv[4] != "-o" {
			t.Fatalf("argv = %q", argv)
		}
		calls = append(calls, argv[3])
		// line N -> a 10pt-high box at y = 100 + 12*N on page 1
		var n int
		for _, c := range argv[3] {
			if c == ':' {
				break
			}
			n = n*10 + int(c-'0')
		}
		v := 100 + 12*float64(n)
		return []byte("Page:1\nh:72\nv:" + ftoa(v) + "\nW:" + ftoa(100+float64(n)) + "\nH:10\n"), nil
	}}
	boxes, err := b.Forward(context.Background(), p, filepath.Join(p.Root, "main.pdf"), "chap/intro.tex", edit.LineRange{Start: 1, End: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != MaxSamples || MaxSamples > 8 {
		t.Fatalf("%d synctex calls, want %d (<= 8)", len(calls), MaxSamples)
	}
	wantPrefix := "1:0:" + filepath.Join(p.Root, "chap", "intro.tex")
	if calls[0] != wantPrefix || !strings.HasPrefix(calls[len(calls)-1], "200:0:") {
		t.Errorf("first/last call = %q / %q", calls[0], calls[len(calls)-1])
	}
	if len(boxes) != 1 {
		t.Fatalf("want one merged box, got %+v", boxes)
	}
	if b := boxes[0]; b.Page != 1 || !near(b.X, 72) || !near(b.Y, 102) || !near(b.H, 12*200-12*1+10) || !near(b.W, 300) {
		t.Errorf("merged box = %+v", b)
	}
}

func TestForwardSeparatesDistantBoxes(t *testing.T) {
	p := testProject(t)
	b := Bridge{Run: func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		if strings.HasPrefix(argv[3], "1:") {
			return []byte("Page:1\nh:72\nv:110\nW:100\nH:10\n"), nil
		}
		return []byte("Page:1\nh:72\nv:500\nW:100\nH:10\nPage:2\nh:72\nv:110\nW:100\nH:10\n"), nil
	}}
	boxes, err := b.Forward(context.Background(), p, "main.pdf", "main.tex", edit.LineRange{Start: 1, End: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != 3 {
		t.Fatalf("want 3 boxes (2 far apart on page 1, 1 on page 2), got %+v", boxes)
	}
}

func TestForwardOutside(t *testing.T) {
	p := testProject(t)
	b := Bridge{Run: func(context.Context, []string, string) ([]byte, error) { return nil, nil }}
	if _, err := b.Forward(context.Background(), p, "main.pdf", "../x.tex", edit.LineRange{Start: 1, End: 1}); err == nil {
		t.Fatal("expected error")
	}
}

// TestForwardSkipsMarkupLines: a line that is only math or environment
// markup (\[, \], \begin{..}, \end{..}) maps to the neighbouring paragraph
// in SyncTeX, so it is not sampled when the range has real content.
func TestForwardSkipsMarkupLines(t *testing.T) {
	p := testProject(t)
	src := "Some text.\n\\[\n  a = b\n\\]\n\\begin{equation*}\n\\end{equation*}\n"
	os.WriteFile(filepath.Join(p.Root, "main.tex"), []byte(src), 0o644)
	var lines []string
	b := Bridge{Run: func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		lines = append(lines, strings.SplitN(argv[3], ":", 2)[0])
		return []byte("Page:1\nh:72\nv:110\nW:100\nH:10\n"), nil
	}}
	if _, err := b.Forward(context.Background(), p, "main.pdf", "main.tex", edit.LineRange{Start: 2, End: 4}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(lines, ",") != "3" {
		t.Fatalf("sampled lines %v, want only 3", lines)
	}
	// A range of markup only still gets a highlight.
	lines = nil
	if _, err := b.Forward(context.Background(), p, "main.pdf", "main.tex", edit.LineRange{Start: 5, End: 6}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(lines, ",") != "5,6" {
		t.Fatalf("markup-only range sampled %v, want 5,6", lines)
	}
}

// TestForwardKeepsParagraphAndDisplayApart: a paragraph line and a display
// equation below it (about 11pt apart) stay two boxes, not one wide one.
func TestForwardKeepsParagraphAndDisplayApart(t *testing.T) {
	p := testProject(t)
	b := Bridge{Run: func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		if strings.HasPrefix(argv[3], "1:") {
			return []byte("Page:1\nh:133\nv:237.8\nW:343\nH:10.7\n"), nil
		}
		return []byte("Page:1\nh:277\nv:277.8\nW:55.7\nH:29.1\n"), nil
	}}
	boxes, err := b.Forward(context.Background(), p, "main.pdf", "main.tex", edit.LineRange{Start: 1, End: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != 2 {
		t.Fatalf("want 2 boxes, got %+v", boxes)
	}
}
