package edit

import (
	"regexp"
	"strings"
)

const maxBlockLines = 40

var envNames = map[string]bool{
	"equation": true, "align": true, "gather": true, "multline": true,
	"figure": true, "table": true, "tabular": true, "itemize": true, "enumerate": true,
}

var envRe = regexp.MustCompile(`\\(begin|end)\{([A-Za-z]+)\*?\}`)

// BlockAt returns the range shown for editing at the 1-based line: the
// innermost enclosing supported environment, else the blank-line-delimited
// paragraph, capped to 40 lines centred on line.
func BlockAt(lines []string, line int) LineRange {
	if len(lines) == 0 {
		return LineRange{1, 1}
	}
	if line < 1 {
		line = 1
	}
	if line > len(lines) {
		line = len(lines)
	}
	r, ok := enclosingEnv(lines, line)
	if !ok {
		r = paragraph(lines, line)
	}
	return capRange(r, line)
}

func enclosingEnv(lines []string, line int) (LineRange, bool) {
	type open struct {
		name string
		at   int
	}
	var stack []open
	best := LineRange{}
	found := false
	for i, l := range lines {
		for _, m := range envRe.FindAllStringSubmatch(l, -1) {
			name := m[2]
			if !envNames[name] {
				continue
			}
			if m[1] == "begin" {
				stack = append(stack, open{name, i + 1})
				continue
			}
			for k := len(stack) - 1; k >= 0; k-- {
				if stack[k].name != name {
					continue
				}
				r := LineRange{stack[k].at, i + 1}
				stack = stack[:k]
				if r.Start <= line && line <= r.End &&
					(!found || r.End-r.Start < best.End-best.Start) {
					best, found = r, true
				}
				break
			}
		}
	}
	return best, found
}

func paragraph(lines []string, line int) LineRange {
	// A blank line inside display math (\[ … \] or $$ … $$) is a LaTeX error,
	// not a paragraph break: keep the equation and its paragraph together.
	inMath := displayMath(lines)
	blank := func(i int) bool { return !inMath[i-1] && strings.TrimSpace(lines[i-1]) == "" }
	if blank(line) {
		return LineRange{line, line}
	}
	s, e := line, line
	for s > 1 && !blank(s-1) {
		s--
	}
	for e < len(lines) && !blank(e+1) {
		e++
	}
	return LineRange{s, e}
}

// displayMath reports, per line, whether the line lies inside a display-math
// span opened by \[ or $$ on an earlier line and not yet closed. \\[2pt]
// (a line break with spacing) and comments are not math delimiters. An
// unclosed span ends at the file's end; as a guard against a stray \[ it
// is dropped if it runs past maxBlockLines.
func displayMath(lines []string) []bool {
	in := make([]bool, len(lines))
	open := -1 // line index where the current span opened, or -1
	var dollar bool
	for i, l := range lines {
		if open >= 0 && i > open {
			in[i] = true
		}
		for j := 0; j < len(l); j++ {
			c := l[j]
			if c == '\\' && j+1 < len(l) {
				n := l[j+1]
				switch {
				case n == '[' && open < 0 && !(j > 0 && l[j-1] == '\\'):
					open, dollar = i, false
				case n == ']' && open >= 0 && !dollar:
					in[i] = false
					open = -1
				}
				j++ // skip the escaped character (\\, \%, \$, \[ …)
				continue
			}
			if c == '%' {
				break // comment
			}
			if c == '$' && j+1 < len(l) && l[j+1] == '$' {
				if open < 0 {
					open, dollar = i, true
				} else if dollar {
					in[i] = false
					open = -1
				}
				j++
			}
		}
		if open >= 0 && i-open > maxBlockLines {
			for k := open + 1; k <= i; k++ {
				in[k] = false
			}
			open = -1
		}
	}
	return in
}

func capRange(r LineRange, line int) LineRange {
	if r.End-r.Start+1 <= maxBlockLines {
		return r
	}
	s := line - maxBlockLines/2
	if s < r.Start {
		s = r.Start
	}
	if s+maxBlockLines-1 > r.End {
		s = r.End - maxBlockLines + 1
	}
	return LineRange{s, s + maxBlockLines - 1}
}
