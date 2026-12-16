package project

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// inputRe matches the commands that pull another .tex file into the
// document: \input{f}, \include{f}, \subfile{f}, \import{dir}{f} and
// \subimport{dir}{f} (the starred and "sub" variants too).
var inputRe = regexp.MustCompile(`\\(input|include|subfile|(?:sub)?(?:import|inputfrom|includefrom))\*?\s*\{([^}]*)\}(?:\s*\{([^}]*)\})?`)

// bibRe matches the bibliography files: \bibliography{a,b} (.bib added)
// and biblatex's \addbibresource[opts]{refs.bib}.
var bibRe = regexp.MustCompile(`\\(bibliography|addbibresource|addglobalbib)\s*(?:\[[^\]]*\])?\s*\{([^}]*)\}`)

const maxInputs = 500

// Inputs returns the project-relative files the document uses: the main
// file first, then every .tex file reached through \input, \include,
// \subfile or \import from it (at any depth, commented-out lines skipped),
// and the .bib files named by \bibliography or \addbibresource.
// Files outside the project or missing on disk are left out.
func (p Project) Inputs() []string {
	mainRel, err := p.Rel(p.Main)
	if err != nil {
		return nil
	}
	seen := map[string]bool{mainRel: true}
	out := []string{mainRel}
	queue := []string{p.Main}
	for len(queue) > 0 && len(out) < maxInputs {
		file := queue[0]
		queue = queue[1:]
		src, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		dir := filepath.Dir(file)
		for _, line := range strings.Split(string(src), "\n") {
			line = stripComment(line)
			for _, m := range bibRe.FindAllStringSubmatch(line, -1) {
				for _, name := range strings.Split(m[2], ",") {
					name = strings.TrimSpace(name)
					if name == "" {
						continue
					}
					if !strings.EqualFold(filepath.Ext(name), ".bib") {
						name += ".bib"
					}
					abs := filepath.Join(filepath.Dir(p.Main), filepath.FromSlash(name))
					if rel, err := p.Rel(abs); err == nil && !seen[rel] {
						if _, err := os.Stat(abs); err == nil {
							seen[rel] = true
							out = append(out, rel)
						}
					}
				}
			}
			for _, m := range inputRe.FindAllStringSubmatch(line, -1) {
				name := strings.TrimSpace(m[2])
				base := filepath.Dir(p.Main) // \input paths are relative to the main file's folder
				if strings.Contains(m[1], "import") || strings.Contains(m[1], "from") {
					// \import{dir}{file}; \subimport is relative to the current file
					if m[3] == "" {
						continue
					}
					if strings.HasPrefix(m[1], "sub") {
						base = dir
					}
					base = filepath.Join(base, strings.TrimSpace(m[2]))
					name = strings.TrimSpace(m[3])
				} else if m[1] == "subfile" {
					base = dir
				}
				if name == "" {
					continue
				}
				if !strings.EqualFold(filepath.Ext(name), ".tex") {
					name += ".tex"
				}
				abs := name
				if !filepath.IsAbs(abs) {
					abs = filepath.Join(base, filepath.FromSlash(name))
				}
				rel, err := p.Rel(abs)
				if err != nil || seen[rel] {
					continue
				}
				if _, err := os.Stat(abs); err != nil {
					continue
				}
				seen[rel] = true
				out = append(out, rel)
				queue = append(queue, abs)
			}
		}
	}
	return out
}

// stripComment drops a % comment (an unescaped %) from a line.
func stripComment(line string) string {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '%':
			return line[:i]
		}
	}
	return line
}
