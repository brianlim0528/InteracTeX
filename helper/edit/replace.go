package edit

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrConflict means the file no longer matches what the editor loaded.
var ErrConflict = errors.New("conflict")

// SplitLines splits file bytes into lines without terminators. eol is "\r\n"
// if the file contains any CRLF, else "\n". A trailing newline yields no
// extra empty line.
func SplitLines(b []byte) (lines []string, eol string) {
	eol = "\n"
	if bytes.Contains(b, []byte("\r\n")) {
		eol = "\r\n"
	}
	if len(b) == 0 {
		return nil, eol
	}
	s := string(b)
	s = strings.TrimSuffix(s, "\n")
	lines = strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines, eol
}

// ReplaceRange replaces lines r of the file with replacement, but only if the
// current text of r equals original (both "\n"-joined). The file's eol and
// trailing-newline state are preserved; the write is atomic.
func ReplaceRange(path string, r LineRange, original, replacement string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	lines, eol := SplitLines(data)
	if len(lines) == 0 {
		// An empty file is one empty line, as BlockAt shows it.
		lines = []string{""}
	}
	if r.Start < 1 || r.End < r.Start {
		return fmt.Errorf("invalid range %d-%d", r.Start, r.End)
	}
	if r.End > len(lines) {
		// The file shrank since the range was read.
		return fmt.Errorf("%w: range %d-%d past end (file has %d lines)", ErrConflict, r.Start, r.End, len(lines))
	}
	if strings.Join(lines[r.Start-1:r.End], "\n") != original {
		return ErrConflict
	}
	// An empty replacement deletes the range.
	var repl []string
	if replacement != "" {
		repl = strings.Split(strings.ReplaceAll(replacement, "\r\n", "\n"), "\n")
	}
	out := make([]string, 0, len(lines)-(r.End-r.Start+1)+len(repl))
	out = append(out, lines[:r.Start-1]...)
	out = append(out, repl...)
	out = append(out, lines[r.End:]...)
	text := strings.Join(out, eol)
	if len(out) > 0 && bytes.HasSuffix(data, []byte("\n")) {
		text += eol
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".texview-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after successful rename
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
