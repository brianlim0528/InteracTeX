package edit

import (
	"fmt"
	"reflect"
	"testing"
)

func TestBlockAtParagraph(t *testing.T) {
	lines := []string{"intro", "", "p1", "p2", "p3", "", "last"}
	if got, want := BlockAt(lines, 4), (LineRange{3, 5}); got != want {
		t.Fatalf("got %v want %v", got, want)
	}
	if got, want := BlockAt(lines, 1), (LineRange{1, 1}); got != want {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestBlockAtEquation(t *testing.T) {
	lines := []string{"text", "", `\begin{align}`, "a &= b \\\\", "", "c &= d", `\end{align}`, "after"}
	for _, l := range []int{3, 4, 5, 6, 7} {
		if got, want := BlockAt(lines, l), (LineRange{3, 7}); got != want {
			t.Fatalf("line %d: got %v want %v", l, got, want)
		}
	}
	lines = []string{`\begin{equation*}`, "x", `\end{equation*}`}
	if got, want := BlockAt(lines, 2), (LineRange{1, 3}); got != want {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestBlockAtNestedInnermost(t *testing.T) {
	lines := []string{`\begin{itemize}`, `\item a`, `\begin{enumerate}`, `\item b`, `\end{enumerate}`, `\end{itemize}`}
	if got, want := BlockAt(lines, 4), (LineRange{3, 5}); got != want {
		t.Fatalf("got %v want %v", got, want)
	}
	if got, want := BlockAt(lines, 2), (LineRange{1, 6}); got != want {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestBlockAtCap(t *testing.T) {
	var lines []string
	for i := 0; i < 100; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	got := BlockAt(lines, 50)
	if n := got.End - got.Start + 1; n != 40 || got.Start > 50 || got.End < 50 {
		t.Fatalf("got %v", got)
	}
	got = BlockAt(lines, 1)
	if !reflect.DeepEqual(got, LineRange{1, 40}) {
		t.Fatalf("start clamp: %v", got)
	}
	got = BlockAt(lines, 100)
	if !reflect.DeepEqual(got, LineRange{61, 100}) {
		t.Fatalf("end clamp: %v", got)
	}
}

func TestBlockAtBlankInsideDisplayMath(t *testing.T) {
	lines := []string{
		"before", "",
		"text", `\[`, "  a = b", "", "  c = d", `\]`, "more", "",
		"after",
	}
	for _, at := range []int{3, 5, 6, 7, 9} {
		if got, want := BlockAt(lines, at), (LineRange{3, 9}); got != want {
			t.Fatalf("line %d: got %v want %v", at, got, want)
		}
	}
	if got, want := BlockAt(lines, 11), (LineRange{11, 11}); got != want {
		t.Fatalf("after: got %v want %v", got, want)
	}
}

func TestBlockAtDisplayMathEdgeCases(t *testing.T) {
	// $$ … $$ with a blank line inside
	d := []string{"x", "$$", "", "y", "$$", "", "z"}
	if got, want := BlockAt(d, 4), (LineRange{1, 5}); got != want {
		t.Fatalf("$$: got %v want %v", got, want)
	}
	// \\[2pt] is a line break, % \[ is a comment, one-line \[ \] closes itself
	o := []string{`a \\[2pt] b`, `% \[`, `\[ x \]`, "", "c"}
	if got, want := BlockAt(o, 5), (LineRange{5, 5}); got != want {
		t.Fatalf("not math: got %v want %v", got, want)
	}
	// an unclosed \[ does not swallow the rest of the file
	u := []string{`\[`, "x"}
	for i := 0; i < 50; i++ {
		u = append(u, "", "p")
	}
	if got := BlockAt(u, len(u)); got.End-got.Start > 1 {
		t.Fatalf("unclosed: got %v", got)
	}
}
