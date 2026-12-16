// Package project locates a LaTeX project's root file and chooses its engine.
package project

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
)

// ErrOutside is returned when a path escapes the project Root.
var ErrOutside = errors.New("path is outside the project root")

// Project describes a LaTeX project: Root is the absolute directory of the
// main file, Main is the absolute path of the root .tex file.
type Project struct {
	Root string
	Main string
}

const magicLines = 20

var (
	rootRe   = regexp.MustCompile(`(?i)^\s*%\s*!\s*tex\s+root\s*=\s*(.*?)\s*$`)
	engineRe = regexp.MustCompile(`(?i)^\s*%\s*!\s*tex\s+(?:ts-)?program\s*=\s*(\S+)\s*$`)
)

// firstLines returns up to the first 20 lines of src, without a leading
// UTF-8 BOM, line endings or trailing whitespace.
func firstLines(src []byte) []string {
	src = bytes.TrimPrefix(src, []byte("\xef\xbb\xbf"))
	lines := strings.Split(string(src), "\n")
	if len(lines) > magicLines {
		lines = lines[:magicLines]
	}
	for i, l := range lines {
		lines[i] = strings.TrimRightFunc(l, unicode.IsSpace)
	}
	return lines
}

// Open resolves mainPath to a Project, following a `% !TEX root = <rel>`
// magic comment (first 20 lines, one hop only).
func Open(mainPath string) (Project, error) {
	abs, err := filepath.Abs(mainPath)
	if err != nil {
		return Project{}, err
	}
	src, err := os.ReadFile(abs)
	if err != nil {
		return Project{}, err
	}
	main := abs
	for _, l := range firstLines(src) {
		if m := rootRe.FindStringSubmatch(l); m != nil && m[1] != "" {
			target := filepath.FromSlash(m[1])
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(abs), target)
			}
			target = filepath.Clean(target)
			if st, err := os.Stat(target); err != nil || st.IsDir() {
				return Project{}, fmt.Errorf("root file %q (from %s) not found", m[1], abs)
			}
			main = target
			break
		}
	}
	return Project{Root: filepath.Dir(main), Main: main}, nil
}

func fold(s string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(s)
	}
	return s
}

// resolve returns the cleaned absolute path of p (relative paths are taken
// relative to Root) and its slash-separated path relative to Root.
func (p Project) resolve(path string) (abs, rel string, err error) {
	root := filepath.Clean(p.Root)
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	abs = filepath.Clean(path)
	fr, fa := fold(root), fold(abs)
	if fa == fr {
		return abs, ".", nil
	}
	prefix := fr
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if !strings.HasPrefix(fa, prefix) {
		return "", "", ErrOutside
	}
	return abs, filepath.ToSlash(abs[len(prefix):]), nil
}

// Rel returns path relative to Root with forward slashes. path may be
// absolute or relative to Root. Returns ErrOutside if it escapes Root.
func (p Project) Rel(path string) (string, error) {
	_, rel, err := p.resolve(path)
	return rel, err
}

// Abs is the inverse of Rel. Returns ErrOutside if rel escapes Root.
func (p Project) Abs(rel string) (string, error) {
	abs, _, err := p.resolve(filepath.FromSlash(rel))
	return abs, err
}

var engines = map[string]bool{"pdflatex": true, "xelatex": true, "lualatex": true}

// EngineFromMagic returns the engine named by a `% !TEX program = ...` magic
// comment in the first 20 lines of src, or "" if none/invalid.
func EngineFromMagic(src []byte) string {
	for _, l := range firstLines(src) {
		if m := engineRe.FindStringSubmatch(l); m != nil {
			if e := strings.ToLower(m[1]); engines[e] {
				return e
			}
		}
	}
	return ""
}

// ChooseEngine applies precedence override > magic > setting > pdflatex,
// skipping invalid values at every level.
func ChooseEngine(override, magic, setting string) string {
	for _, e := range []string{override, magic, setting} {
		if engines[e] {
			return e
		}
	}
	return "pdflatex"
}
