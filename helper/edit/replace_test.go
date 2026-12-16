package edit

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.tex")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSplitLines(t *testing.T) {
	l, eol := SplitLines([]byte("a\r\nb\n"))
	if !reflect.DeepEqual(l, []string{"a", "b"}) || eol != "\r\n" {
		t.Fatalf("%q %q", l, eol)
	}
	l, eol = SplitLines([]byte("a\nb"))
	if !reflect.DeepEqual(l, []string{"a", "b"}) || eol != "\n" {
		t.Fatalf("%q %q", l, eol)
	}
	if l, _ = SplitLines(nil); len(l) != 0 {
		t.Fatalf("%q", l)
	}
}

func TestReplaceRangeOK(t *testing.T) {
	p := write(t, "one\ntwo\nthree\nfour\n")
	if err := ReplaceRange(p, LineRange{2, 3}, "two\nthree", "TWO\nx\ny"); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, p), "one\nTWO\nx\ny\nfour\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	// no trailing newline preserved
	p = write(t, "one\ntwo")
	if err := ReplaceRange(p, LineRange{2, 2}, "two", "2"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != "one\n2" {
		t.Fatalf("got %q", got)
	}
}

func TestReplaceRangeCRLFPreserved(t *testing.T) {
	p := write(t, "one\r\ntwo\r\nthree\r\n")
	if err := ReplaceRange(p, LineRange{1, 2}, "one\ntwo", "A\nB\nC"); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, p), "A\r\nB\r\nC\r\nthree\r\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestReplaceRangeConflict(t *testing.T) {
	orig := "one\ntwo\nthree\n"
	p := write(t, orig)
	err := ReplaceRange(p, LineRange{2, 2}, "TWO-changed-elsewhere", "x")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if got := read(t, p); got != orig {
		t.Fatalf("file modified: %q", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatalf("stray files: %v", entries)
	}
}

func TestReplaceRangeOutOfBounds(t *testing.T) {
	p := write(t, "one\ntwo\n")
	for _, r := range []LineRange{{0, 1}, {2, 1}} {
		err := ReplaceRange(p, r, "x", "y")
		if err == nil || errors.Is(err, ErrConflict) {
			t.Fatalf("%v: err = %v", r, err)
		}
	}
	// A well-formed range past the end means the file shrank: a conflict.
	if err := ReplaceRange(p, LineRange{2, 3}, "two\nthree", "y"); !errors.Is(err, ErrConflict) {
		t.Fatalf("shrunk file: err = %v, want ErrConflict", err)
	}
	if got := read(t, p); got != "one\ntwo\n" {
		t.Fatalf("file changed: %q", got)
	}
}

func TestReplaceRangeEmptyDeletes(t *testing.T) {
	p := write(t, "one\ntwo\nthree\nfour\n")
	if err := ReplaceRange(p, LineRange{2, 3}, "two\nthree", ""); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != "one\nfour\n" {
		t.Fatalf("got %q, want the range deleted", got)
	}
	p = write(t, "only")
	if err := ReplaceRange(p, LineRange{1, 1}, "only", ""); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != "" {
		t.Fatalf("got %q, want empty file", got)
	}
}

func TestReplaceRangeEmptyFile(t *testing.T) {
	p := write(t, "")
	if err := ReplaceRange(p, LineRange{1, 1}, "", "hello\nworld"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != "hello\nworld" {
		t.Fatalf("got %q", got)
	}
	p = write(t, "")
	if err := ReplaceRange(p, LineRange{1, 1}, "not empty", "x"); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}
