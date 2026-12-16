// Package synctex maps between source lines and PDF positions using the
// synctex command-line tool shipped with MiKTeX and TeX Live.
package synctex

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/brianlim0528/InteracTeX/helper/edit"
	"github.com/brianlim0528/InteracTeX/helper/project"
)

// Box is a PDF region in points, origin at the top-left of the page.
type Box struct {
	Page int     `json:"page"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

// Bridge runs the synctex CLI. Zero values mean Bin "synctex" and running
// the command with exec.CommandContext.
type Bridge struct {
	Bin string
	Run func(ctx context.Context, argv []string, dir string) ([]byte, error)
}

// MaxSamples caps synctex invocations per forward range (sampled evenly).
// Each one costs a process start (about 275 ms on MiKTeX), so callers that
// map many ranges budget them in units of Samples.
const MaxSamples = 8

// mergeGap is the largest vertical gap (points) between boxes on one page
// that are still shown as one highlight: consecutive text lines touch, but a
// paragraph line and a display equation below it stay separate.
const mergeGap = 4

// ErrNotFound means synctex had no answer for the position.
var ErrNotFound = errors.New("synctex: no matching source")

func (b Bridge) run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	bin := b.Bin
	if bin == "" {
		bin = "synctex"
	}
	argv := append([]string{bin}, args...)
	if b.Run != nil {
		return b.Run(ctx, argv, dir)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	return cmd.Output()
}

// Forward maps lines of relFile to boxes in pdf, merged per page.
func (b Bridge) Forward(ctx context.Context, p project.Project, pdf, relFile string, lines edit.LineRange) ([]Box, error) {
	abs, err := p.Abs(relFile)
	if err != nil {
		return nil, err
	}
	var all []Box
	var firstErr error
	lns, sampled := sample(contentLines(abs, lines))
	for _, n := range lns {
		out, err := b.run(ctx, p.Root, "view", "-i", fmt.Sprintf("%d:0:%s", n, abs), "-o", pdf)
		if err != nil && len(out) == 0 {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		all = append(all, parseView(out)...)
	}
	if len(all) == 0 && firstErr != nil {
		return nil, firstErr
	}
	// Sampled lines of one contiguous range are too far apart to merge by
	// gap, so a sampled range becomes one box per page.
	gap := float64(mergeGap)
	if sampled {
		gap = math.Inf(1)
	}
	return merge(all, gap), nil
}

// Samples is an upper bound on the synctex invocations Forward makes for r.
func Samples(r edit.LineRange) int {
	return min(max(r.End, r.Start)-r.Start+1, MaxSamples)
}

// sample returns at most MaxSamples of lines, evenly spread and always
// including both ends, and whether it had to drop any.
func sample(lines []int) (out []int, sampled bool) {
	n := len(lines)
	if n <= MaxSamples {
		return lines, false
	}
	out = make([]int, MaxSamples)
	for i := range out {
		out[i] = lines[i*(n-1)/(MaxSamples-1)]
	}
	return out, true
}

// merge unions boxes on the same page whose vertical extents overlap or are
// within gap points of each other.
func merge(boxes []Box, gap float64) []Box {
	sort.SliceStable(boxes, func(i, j int) bool {
		if boxes[i].Page != boxes[j].Page {
			return boxes[i].Page < boxes[j].Page
		}
		return boxes[i].Y < boxes[j].Y
	})
	var out []Box
	for _, bx := range boxes {
		if len(out) > 0 {
			last := &out[len(out)-1]
			if last.Page == bx.Page && bx.Y <= last.Y+last.H+gap {
				*last = union(*last, bx)
				continue
			}
		}
		out = append(out, bx)
	}
	return out
}

func union(a, b Box) Box {
	x0, y0 := min(a.X, b.X), min(a.Y, b.Y)
	x1, y1 := max(a.X+a.W, b.X+b.W), max(a.Y+a.H, b.Y+b.H)
	return Box{Page: a.Page, X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// Reverse maps a point on a PDF page (points, top-left origin) to a
// project-relative source file and line.
func (b Bridge) Reverse(ctx context.Context, p project.Project, pdf string, page int, x, y float64) (string, int, error) {
	pos := fmt.Sprintf("%d:%s:%s:%s", page, ftoa(x), ftoa(y), pdf)
	out, err := b.run(ctx, p.Root, "edit", "-o", pos)
	input, line := parseEdit(out)
	if input == "" || line <= 0 {
		if err != nil {
			return "", 0, err
		}
		return "", 0, ErrNotFound
	}
	rel, err := p.Rel(input)
	if err != nil {
		return "", 0, err
	}
	return rel, line, nil
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// parseView reads `synctex view` output records into boxes. Y is converted
// from synctex's baseline v to the box top (v - H).
func parseView(out []byte) []Box {
	var boxes []Box
	var cur Box
	have := 0 // bitmask of h, v, W, H seen for the current record
	flush := func() {
		if cur.Page > 0 && have == 0xF {
			cur.Y -= cur.H
			boxes = append(boxes, cur)
		}
		cur, have = Box{}, 0
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		key, val, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
		if !ok {
			continue
		}
		if key == "Page" {
			flush()
			cur.Page, _ = strconv.Atoi(val)
			continue
		}
		f, err := strconv.ParseFloat(val, 64)
		if err != nil {
			continue
		}
		switch key {
		case "h":
			cur.X, have = f, have|1
		case "v":
			cur.Y, have = f, have|2
		case "W":
			cur.W, have = abs(f), have|4
		case "H":
			cur.H, have = abs(f), have|8
		}
	}
	flush()
	return boxes
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// parseEdit reads the first Input/Line pair of `synctex edit` output.
func parseEdit(out []byte) (input string, line int) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		key, val, ok := strings.Cut(strings.TrimRight(sc.Text(), "\r"), ":")
		if !ok {
			continue
		}
		switch key {
		case "Input":
			if input != "" {
				return input, line
			}
			input = val
		case "Line":
			if line == 0 {
				line, _ = strconv.Atoi(strings.TrimSpace(val))
			}
		}
	}
	return input, line
}

// markupOnly matches a source line holding nothing but math or environment
// delimiters (or a label/comment). SyncTeX maps such lines to the paragraph
// next to them, so they make highlights too big.
var markupOnly = regexp.MustCompile(`^\s*(\\\[|\\\]|\$\$|\\begin\{[^}]*\}(\[[^\]]*\])?|\\end\{[^}]*\}|\\label\{[^}]*\})?\s*(%.*)?$`)

// contentLines narrows r to the lines worth mapping: when r holds any line
// with real content, markup-only and blank lines are dropped.
func contentLines(abs string, r edit.LineRange) []int {
	all := make([]int, 0, r.End-r.Start+1)
	for n := r.Start; n <= max(r.End, r.Start); n++ {
		all = append(all, n)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return all
	}
	src, _ := edit.SplitLines(b)
	var keep []int
	for _, n := range all {
		if n-1 >= len(src) || !markupOnly.MatchString(src[n-1]) {
			keep = append(keep, n)
		}
	}
	if len(keep) == 0 {
		return all
	}
	return keep
}
