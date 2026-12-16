package compile

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/brianlim0528/InteracTeX/helper/project"
)

var (
	// -file-line-error format: "./chap/intro.tex:12: Undefined control sequence."
	fileLineRe = regexp.MustCompile(`^(.+?\.(?:tex|sty|cls|ltx|bbl|def|cfg|clo|dtx)):(\d+): (.*)$`)
	lineNoRe   = regexp.MustCompile(`^l\.(\d+)`)
	rerunRe    = regexp.MustCompile(`Rerun|rerun LaTeX`)
	bibAskRe   = regexp.MustCompile(`Please \(re\)run (?:Biber|BibTeX)|Please rerun BibTeX`)
)

// ParseLog extracts errors from a TeX log. It prefers -file-line-error lines
// ("./x.tex:12: msg"); if there are none it falls back to "! msg" followed by
// "l.12". Files are reported project-relative; a file outside the project
// gets File "" and its path is prefixed to Msg.
func ParseLog(log []byte, p project.Project) []Problem {
	lines := strings.Split(strings.ReplaceAll(string(log), "\r\n", "\n"), "\n")
	var out []Problem
	seen := map[Problem]bool{}
	add := func(pr Problem) {
		if !seen[pr] {
			seen[pr] = true
			out = append(out, pr)
		}
	}
	for _, l := range lines {
		m := fileLineRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		file, msg := m[1], strings.TrimSpace(m[3])
		if rel, err := p.Rel(filepath.FromSlash(file)); err == nil {
			add(Problem{File: rel, Line: n, Msg: msg})
		} else {
			add(Problem{Line: n, Msg: file + ": " + msg})
		}
	}
	if len(out) > 0 {
		return out
	}
	mainRel, _ := p.Rel(p.Main)
	for i, l := range lines {
		if !strings.HasPrefix(l, "! ") {
			continue
		}
		pr := Problem{File: mainRel, Msg: strings.TrimSpace(l[2:])}
		for j := i + 1; j < len(lines) && j < i+30; j++ {
			if strings.HasPrefix(lines[j], "! ") {
				break
			}
			if m := lineNoRe.FindStringSubmatch(lines[j]); m != nil {
				pr.Line, _ = strconv.Atoi(m[1])
				break
			}
		}
		add(pr)
	}
	return out
}

// NeedsRerun reports whether the log asks for another engine pass.
func NeedsRerun(log []byte) bool {
	return rerunRe.Match(log)
}

// bibTool returns the bibliography tool the last engine pass asked for,
// regardless of staleness: biber if <job>.bcf exists, bibtex if <job>.aux
// has \bibdata, else "".
func bibTool(dir, jobname string) string {
	if _, err := os.Stat(filepath.Join(dir, jobname+".bcf")); err == nil {
		return "biber"
	}
	aux, err := os.ReadFile(filepath.Join(dir, jobname+".aux"))
	if err == nil && bytes.Contains(aux, []byte(`\bibdata{`)) {
		return "bibtex"
	}
	return ""
}

// NeedsBib returns the tool to run ("biber", "bibtex" or "") when the
// document uses a bibliography and <job>.bbl is missing or older than any
// .bib file under dir. Changes to the citations themselves are detected by
// Build comparing the bibliography-related content of .aux/.bcf.
func NeedsBib(dir, jobname string) string {
	tool := bibTool(dir, jobname)
	if tool == "" {
		return ""
	}
	bbl, err := os.Stat(filepath.Join(dir, jobname+".bbl"))
	if err != nil {
		return tool
	}
	stale := false
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if stale {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".bib") {
			if info, err := d.Info(); err == nil && info.ModTime().After(bbl.ModTime()) {
				stale = true
			}
		}
		return nil
	})
	if stale {
		return tool
	}
	return ""
}

// bibKey is the bibliography-relevant content of the job's .bcf (biber) or
// the \citation/\bibdata/\bibstyle lines of its .aux (bibtex). A change
// between passes means the bibliography must be regenerated.
func bibKey(dir, jobname string) string {
	if b, err := os.ReadFile(filepath.Join(dir, jobname+".bcf")); err == nil {
		return string(b)
	}
	aux, err := os.ReadFile(filepath.Join(dir, jobname+".aux"))
	if err != nil {
		return ""
	}
	var sb strings.Builder
	for _, l := range strings.Split(string(aux), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, `\citation`) || strings.HasPrefix(l, `\bibdata`) || strings.HasPrefix(l, `\bibstyle`) {
			sb.WriteString(l)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}
