// Package compile runs a LaTeX engine (plus bibtex/biber and reruns) on a
// project without latexmk.
package compile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/project"
)

// Problem is one error from a build. File is project-relative ("" if the
// file is outside the project or unknown).
type Problem struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Msg  string `json:"msg"`
}

// Result describes one build.
type Result struct {
	OK       bool
	PDF      string // absolute path of the output PDF
	Problems []Problem
	Engine   string
	NoLatex  bool
	Duration time.Duration
}

// Runner builds projects. Zero values mean exec.LookPath and a 120 s
// per-process timeout.
type Runner struct {
	LookPath func(string) (string, error)
	Timeout  time.Duration
	// OutDir, when set, receives everything the build writes (.aux, .log,
	// .synctex.gz, the PDF, the bibliography files) instead of the project
	// folder, which is then left untouched. The engine still runs in the
	// project folder, so \input paths resolve as usual.
	OutDir string
}

// DefaultTimeout is the per-process hang limit.
const DefaultTimeout = 120 * time.Second

const maxPasses = 4

// engineArgs are fixed; -shell-escape is never passed.
var engineArgs = []string{"-synctex=1", "-interaction=nonstopmode", "-file-line-error", "-halt-on-error"}

var errTimeout = errors.New("timed out")

// Build compiles p.Main with engine in p.Root: one engine pass, bibtex/biber
// if needed, then reruns while the log asks (at most 4 engine passes).
func (r Runner) Build(ctx context.Context, p project.Project, engine string) Result {
	start := time.Now()
	res := Result{Engine: engine}
	defer func() { res.Duration = time.Since(start) }()

	lookPath := r.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	bin, err := lookPath(engine)
	if err != nil {
		res.NoLatex = true
		res.Problems = []Problem{{Msg: fmt.Sprintf("%s not found: install MiKTeX or TeX Live", engine)}}
		return res
	}

	src := p.Root // where the engine runs
	dir := p.Root // where its output goes
	base := filepath.Base(p.Main)
	job := strings.TrimSuffix(base, filepath.Ext(base))
	args := append([]string{}, engineArgs...)
	if r.OutDir != "" {
		dir = r.OutDir
		if err := mirrorDirs(p.Root, dir); err != nil {
			res.Problems = []Problem{{Msg: "cannot prepare the build folder: " + err.Error()}}
			return res
		}
		args = append(args, "-output-directory="+dir)
	}
	args = append(args, base)
	logPath := filepath.Join(dir, job+".log")
	res.PDF = filepath.Join(dir, job+".pdf")

	keyBefore := bibKey(dir, job)
	bibDone := false
	for pass := 1; pass <= maxPasses; pass++ {
		_, err := r.exec(ctx, bin, args, src, nil)
		log, _ := os.ReadFile(logPath)
		if err != nil {
			res.Problems = failure(engine, err, log, p)
			return res
		}
		if pass == 1 && !bibDone {
			tool := NeedsBib(dir, job)
			if t := bibTool(dir, job); tool == "" && t != "" &&
				(bibKey(dir, job) != keyBefore || bibAskRe.Match(log)) {
				tool = t
			}
			if tool != "" {
				bibDone = true
				if pr := r.runBib(ctx, lookPath, tool, job, dir, src); pr != nil {
					res.Problems = append(res.Problems, *pr)
					if ctx.Err() != nil {
						return res
					}
				}
				continue // the bibliography needs another engine pass
			}
		}
		if !NeedsRerun(log) {
			break
		}
	}
	if _, err := os.Stat(res.PDF); err != nil {
		res.Problems = append(res.Problems, Problem{Msg: "no PDF was produced"})
		return res
	}
	res.OK = true
	return res
}

// failure turns a failed engine run into problems.
func failure(engine string, err error, log []byte, p project.Project) []Problem {
	switch {
	case errors.Is(err, errTimeout):
		return append([]Problem{{Msg: fmt.Sprintf("%s %v and was stopped (missing package prompt or endless loop?)", engine, err)}},
			ParseLog(log, p)...)
	case errors.Is(err, context.Canceled):
		return []Problem{{Msg: "build cancelled"}}
	}
	probs := ParseLog(log, p)
	if len(probs) == 0 {
		probs = []Problem{{Msg: fmt.Sprintf("%s failed: %v", engine, err)}}
	}
	return probs
}

// runBib runs bibtex or biber in dir (where the .aux/.bcf are); the .bib and
// .bst files are looked up in the project folder src too.
func (r Runner) runBib(ctx context.Context, lookPath func(string) (string, error), tool, job, dir, src string) *Problem {
	bin, err := lookPath(tool)
	if err != nil {
		return &Problem{Msg: tool + " not found; bibliography not updated"}
	}
	var env []string
	if dir != src {
		// A trailing list separator keeps the default search path after it.
		sep := string(os.PathListSeparator)
		env = []string{"BIBINPUTS=" + src + sep, "BSTINPUTS=" + src + sep}
	}
	out, err := r.exec(ctx, bin, []string{job}, dir, env)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if i := strings.LastIndex(msg, "\n"); len(msg) > 400 && i >= 0 {
			msg = msg[i+1:]
		}
		return &Problem{Msg: fmt.Sprintf("%s failed (%v): %s", tool, err, msg)}
	}
	return nil
}

// exec runs bin with a per-process timeout, killing the whole process tree
// on timeout or cancellation. stdin is empty so a prompt cannot block.
func (r Runner) exec(ctx context.Context, bin string, args []string, dir string, env []string) ([]byte, error) {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Dir = dir
	// TeX Live wraps log lines at 79 columns unless told otherwise.
	cmd.Env = append(append(os.Environ(), "max_print_line=10000", "error_line=254", "half_error_line=238"), env...)
	var out bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &out, max: 64 << 10}
	cmd.Stderr = cmd.Stdout
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = 3 * time.Second

	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return out.Bytes(), ctx.Err()
		}
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return out.Bytes(), fmt.Errorf("%w after %v", errTimeout, timeout)
		}
	}
	return out.Bytes(), err
}

// limitedBuffer keeps at most max bytes (the tail is dropped).
type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

// mirrorDirs creates out and, inside it, every folder of the project that
// holds a .tex file: \include writes each chapter's .aux next to where the
// chapter is, relative to the output directory, and the engine does not
// create those folders itself.
func mirrorDirs(root, out string) error {
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	n := 0
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || path == root {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || n > 2000 {
				return filepath.SkipDir
			}
			n++
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".tex") {
			return nil
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil || rel == "." {
			return nil
		}
		return os.MkdirAll(filepath.Join(out, rel), 0o700)
	})
}

// Engines are the engines InteracTeX can run, in the order of preference
// when falling back.
var Engines = []string{"pdflatex", "xelatex", "lualatex"}

// Installed lists the engines found on PATH (a lookup per engine, so it is
// cheap enough to ask before every build and notices an install made while
// the viewer runs).
func (r Runner) Installed() []string {
	lookPath := r.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	var out []string
	for _, e := range Engines {
		if _, err := lookPath(e); err == nil {
			out = append(out, e)
		}
	}
	return out
}
