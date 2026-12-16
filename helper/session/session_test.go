package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/compile"
	"github.com/brianlim0528/InteracTeX/helper/edit"
	"github.com/brianlim0528/InteracTeX/helper/project"
	"github.com/brianlim0528/InteracTeX/helper/synctex"
)

type buildCall struct {
	engine string
	main   string // content of main.tex when Build was called
}

type fakeBuilder struct {
	mu     sync.Mutex
	calls  []buildCall
	fail   func(n int) bool          // n is 1-based call number
	block  func(n int) chan struct{} // if non-nil result, Build waits on it
	noTeX  bool
	active int
	maxAct int
}

func (f *fakeBuilder) Build(ctx context.Context, p project.Project, engine string) compile.Result {
	main, _ := os.ReadFile(p.Main)
	f.mu.Lock()
	f.calls = append(f.calls, buildCall{engine, string(main)})
	n := len(f.calls)
	f.active++
	if f.active > f.maxAct {
		f.maxAct = f.active
	}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
	if f.block != nil {
		if ch := f.block(n); ch != nil {
			select {
			case <-ch:
			case <-ctx.Done():
			}
		}
	}
	if f.noTeX {
		return compile.Result{NoLatex: true, Engine: engine}
	}
	pdf := filepath.Join(p.Root, "main.pdf")
	// Like a real engine, every run (even a failing one) rewrites the synctex file.
	os.WriteFile(filepath.Join(p.Root, "main.synctex.gz"), []byte(fmt.Sprintf("sync-%d", n)), 0o644)
	if f.fail != nil && f.fail(n) {
		return compile.Result{Engine: engine, PDF: pdf, Problems: []compile.Problem{{File: "main.tex", Line: 1, Msg: "boom"}}}
	}
	os.WriteFile(pdf, []byte(fmt.Sprintf("%%PDF-%d", n)), 0o644)
	return compile.Result{OK: true, Engine: engine, PDF: pdf}
}

func (f *fakeBuilder) Calls() []buildCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]buildCall(nil), f.calls...)
}

type fakeMapper struct {
	mu     sync.Mutex
	files  []string
	block  chan struct{} // if non-nil, Forward waits on it
	active int
	maxAct int
}

// Forward returns one box per range: Y = first line, H = number of lines.
func (m *fakeMapper) Forward(ctx context.Context, p project.Project, pdf, rel string, r edit.LineRange) ([]synctex.Box, error) {
	m.mu.Lock()
	m.files = append(m.files, rel)
	m.active++
	m.maxAct = max(m.maxAct, m.active)
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.active--; m.mu.Unlock() }()
	if m.block != nil {
		select {
		case <-m.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		time.Sleep(time.Millisecond) // let workers overlap
	}
	return []synctex.Box{{Page: 1, Y: float64(r.Start), H: float64(r.End - r.Start + 1)}}, nil
}

type fixture struct {
	p   project.Project
	b   *fakeBuilder
	m   *fakeMapper
	s   *Session
	ev  <-chan Event
	all []Event
}

func setup(t *testing.T, b *fakeBuilder, setting string) *fixture {
	t.Helper()
	f := setupWith(t, b, setting)
	f.b = b
	return f
}

// setupWith runs a session on any Builder (fixture.b stays nil).
func setupWith(t *testing.T, b Builder, setting string) *fixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), "my paper")
	os.MkdirAll(filepath.Join(root, "chap"), 0o755)
	os.MkdirAll(filepath.Join(root, ".git"), 0o755)
	write(t, filepath.Join(root, "main.tex"), "l1\nl2\nl3\nl4\n")
	write(t, filepath.Join(root, "chap", "intro.tex"), "i1\ni2\ni3\n")
	p := project.Project{Root: root, Main: filepath.Join(root, "main.tex")}
	m := &fakeMapper{}
	s := New(p, b, m, setting)
	ev, cancelSub := s.Subscribe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not return after cancel")
		}
		cancelSub()
	})
	return &fixture{p: p, m: m, s: s, ev: ev}
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// next returns the next event satisfying pred, failing after timeout.
func (f *fixture) next(t *testing.T, timeout time.Duration, pred func(Event) bool) Event {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case e := <-f.ev:
			f.all = append(f.all, e)
			if pred(e) {
				return e
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event; got %+v", f.all)
			return Event{}
		}
	}
}

// drain collects events for d.
func (f *fixture) drain(d time.Duration) []Event {
	var out []Event
	deadline := time.After(d)
	for {
		select {
		case e := <-f.ev:
			f.all = append(f.all, e)
			out = append(out, e)
		case <-deadline:
			return out
		}
	}
}

func isBuild(e Event) bool   { return e.Type == "build" }
func isChanges(e Event) bool { return e.Type == "changes" }

func TestBuildsOnStart(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	e := f.next(t, 3*time.Second, isBuild)
	bd := e.Data.(BuildData)
	if !bd.OK || bd.Version != 1 || bd.Engine != "pdflatex" {
		t.Fatalf("build = %+v", bd)
	}
	for _, e := range f.drain(500 * time.Millisecond) {
		if isChanges(e) {
			t.Fatalf("first build emitted changes: %+v", e)
		}
	}
	for _, e := range f.all {
		if isChanges(e) {
			t.Fatalf("first build emitted changes: %+v", e)
		}
	}
	path, v := f.s.PDF()
	data, v2 := f.s.PDFData()
	if v != 1 || v2 != 1 || filepath.Base(path) != "main.pdf" || filepath.Dir(path) == f.p.Root || string(data) != "%PDF-1" {
		t.Fatalf("PDF() = %q,%d PDFData = %q,%d", path, v, data, v2)
	}
}

func TestBurstOfSavesOneFinalBuild(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	mainPath := filepath.Join(f.p.Root, "main.tex")
	final := ""
	for i := 1; i <= 5; i++ {
		final = fmt.Sprintf("l1\nedit %d\nl3\nl4\nadded %d\n", i, i)
		write(t, mainPath, final)
		time.Sleep(50 * time.Millisecond)
	}
	f.drain(2 * time.Second)
	calls := f.b.Calls()
	if n := len(calls) - 1; n < 1 || n > 2 {
		t.Fatalf("%d builds after the burst, want 1 or 2", n)
	}
	if calls[len(calls)-1].main != final {
		t.Fatalf("last build saw %q, want %q", calls[len(calls)-1].main, final)
	}
	var last *ChangesData
	for _, e := range f.all {
		if isChanges(e) {
			cd := e.Data.(ChangesData)
			last = &cd
		}
	}
	if last == nil {
		t.Fatal("no changes event")
	}
	// final vs seed: line 2 modified, line 5 added -> ranges {2,2},{5,5}
	want := []synctex.Box{{Page: 1, Y: 2, H: 1}, {Page: 1, Y: 5, H: 1}}
	if last.File != "main.tex" || fmt.Sprint(last.Boxes) != fmt.Sprint(want) || last.By != "other" {
		t.Fatalf("last changes = %+v, want boxes %+v", *last, want)
	}
}

func TestChangeDuringBuildQueuesOne(t *testing.T) {
	release := make(chan struct{})
	b := &fakeBuilder{block: func(n int) chan struct{} {
		if n == 2 {
			return release
		}
		return nil
	}}
	f := setup(t, b, "")
	f.next(t, 3*time.Second, isBuild)
	mainPath := filepath.Join(f.p.Root, "main.tex")
	write(t, mainPath, "a\n")
	deadline := time.Now().Add(3 * time.Second)
	for len(b.Calls()) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if len(b.Calls()) != 2 {
		t.Fatalf("second build did not start")
	}
	for i := 0; i < 3; i++ {
		write(t, mainPath, fmt.Sprintf("during %d\n", i))
		time.Sleep(200 * time.Millisecond)
	}
	close(release)
	f.drain(2 * time.Second)
	calls := b.Calls()
	if len(calls) != 3 {
		t.Fatalf("%d builds, want 3 (initial, blocked, exactly one queued)", len(calls))
	}
	if calls[2].main != "during 2\n" {
		t.Fatalf("queued build saw %q", calls[2].main)
	}
	b.mu.Lock()
	maxAct := b.maxAct
	b.mu.Unlock()
	if maxAct != 1 {
		t.Fatalf("%d builds ran concurrently", maxAct)
	}
}

func TestFailedBuildKeepsPDF(t *testing.T) {
	b := &fakeBuilder{fail: func(n int) bool { return n == 2 }}
	f := setup(t, b, "")
	f.next(t, 3*time.Second, isBuild)
	write(t, filepath.Join(f.p.Root, "main.tex"), "broken\n")
	e := f.next(t, 3*time.Second, isBuild)
	bd := e.Data.(BuildData)
	if bd.OK || bd.Version != 1 || len(bd.Problems) != 1 {
		t.Fatalf("failed build event = %+v", bd)
	}
	if _, v := f.s.PDF(); v != 1 {
		t.Fatalf("version = %d, want 1", v)
	}
	if data, _ := f.s.PDFData(); string(data) != "%PDF-1" {
		t.Fatalf("PDF data = %q, want the last good PDF", data)
	}
	// The next good build diffs against the last good snapshot.
	write(t, filepath.Join(f.p.Root, "main.tex"), "l1\nl2\nfixed\nl4\n")
	e = f.next(t, 3*time.Second, isChanges)
	if cd := e.Data.(ChangesData); fmt.Sprint(cd.Boxes) != fmt.Sprint([]synctex.Box{{Page: 1, Y: 3, H: 1}}) {
		t.Fatalf("changes = %+v", cd)
	}
}

func TestHintTintsClaude(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	f.s.Hint(filepath.Join(f.p.Root, "main.tex")) // absolute path, as the mod sends
	write(t, filepath.Join(f.p.Root, "main.tex"), "l1\nclaude\nl3\nl4\n")
	e := f.next(t, 3*time.Second, isChanges)
	if cd := e.Data.(ChangesData); cd.By != "claude" {
		t.Fatalf("by = %q, want claude", cd.By)
	}
	write(t, filepath.Join(f.p.Root, "main.tex"), "l1\nclaude\nuser\nl4\n")
	e = f.next(t, 3*time.Second, isChanges)
	if cd := e.Data.(ChangesData); cd.By != "other" {
		t.Fatalf("hint not consumed: by = %q", cd.By)
	}
}

func TestIncludedFileChange(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	write(t, filepath.Join(f.p.Root, "chap", "intro.tex"), "i1\nI2\ni3\n")
	b := f.next(t, 3*time.Second, isBuild).Data.(BuildData)
	e := f.next(t, 3*time.Second, isChanges)
	cd := e.Data.(ChangesData)
	if cd.Version != b.Version || cd.Version < 2 {
		t.Fatalf("changes version %d, build version %d", cd.Version, b.Version)
	}
	if cd.File != "chap/intro.tex" || fmt.Sprint(cd.Boxes) != fmt.Sprint([]synctex.Box{{Page: 1, Y: 2, H: 1}}) {
		t.Fatalf("changes = %+v", cd)
	}
}

func TestIgnoresHiddenAndOutputFiles(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	write(t, filepath.Join(f.p.Root, ".git", "x.tex"), "hidden\n")
	write(t, filepath.Join(f.p.Root, "main.aux"), "aux\n")
	f.drain(800 * time.Millisecond)
	if n := len(f.b.Calls()); n != 1 {
		t.Fatalf("%d builds, want 1", n)
	}
}

func TestEngineSelection(t *testing.T) {
	b := &fakeBuilder{}
	f := setup(t, b, "LuaLaTeX") // plugin setting, case-insensitive
	if e := f.next(t, 3*time.Second, isBuild); e.Data.(BuildData).Engine != "lualatex" {
		t.Fatalf("setting engine: %+v", e.Data)
	}
	write(t, filepath.Join(f.p.Root, "main.tex"), "% !TEX program = xelatex\nl1\n")
	if e := f.next(t, 3*time.Second, isBuild); e.Data.(BuildData).Engine != "xelatex" {
		t.Fatalf("magic engine: %+v", e.Data)
	}
	f.s.SetEngine("PDFLaTeX")
	if e := f.next(t, 3*time.Second, isBuild); e.Data.(BuildData).Engine != "pdflatex" {
		t.Fatalf("toolbar engine: %+v", e.Data)
	}
}

func TestNoLatexStatus(t *testing.T) {
	f := setup(t, &fakeBuilder{noTeX: true}, "")
	f.next(t, 3*time.Second, func(e Event) bool {
		return e.Type == "status" && e.Data.(StatusData).State == "nolatex"
	})
}

func TestSubscribeReplaysState(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	f.drain(300 * time.Millisecond)
	ch, cancel := f.s.Subscribe()
	defer cancel()
	e1, e2 := <-ch, <-ch
	if e1.Type != "status" || e1.Data.(StatusData).State != "idle" || e2.Type != "build" || !e2.Data.(BuildData).OK {
		t.Fatalf("replay = %+v, %+v", e1, e2)
	}
}

// TestSynctexSnapshot: the PDF path used for SyncTeX points at a kept copy
// of the last good build's PDF and synctex file, which a later failed build
// (overwriting main.synctex.gz in the project) does not touch.
func TestSynctexSnapshot(t *testing.T) {
	b := &fakeBuilder{fail: func(n int) bool { return n == 2 }}
	f := setup(t, b, "")
	f.next(t, 3*time.Second, isBuild)
	path, _ := f.s.PDF()
	kept := filepath.Join(filepath.Dir(path), "main.synctex.gz")
	check := func(wantSync string) {
		t.Helper()
		if got, _ := os.ReadFile(path); string(got) != "%PDF-1" {
			t.Fatalf("kept PDF = %q", got)
		}
		if got, _ := os.ReadFile(kept); string(got) != wantSync {
			t.Fatalf("kept synctex = %q, want %q", got, wantSync)
		}
	}
	check("sync-1")
	write(t, filepath.Join(f.p.Root, "main.tex"), "broken\n")
	if e := f.next(t, 3*time.Second, isBuild); e.Data.(BuildData).OK {
		t.Fatal("second build should fail")
	}
	if got, _ := os.ReadFile(filepath.Join(f.p.Root, "main.synctex.gz")); string(got) != "sync-2" {
		t.Fatalf("project synctex = %q (fake should have overwritten it)", got)
	}
	if p2, _ := f.s.PDF(); p2 != path {
		t.Fatalf("PDF path changed after failed build: %q -> %q", path, p2)
	}
	check("sync-1")
}

// TestBuildBeforeChanges: the build event and the idle state go out before
// SyncTeX runs, so a slow mapping never delays the PDF refresh; the changes
// follow, tagged with the build's version.
func TestBuildBeforeChanges(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	f.drain(300 * time.Millisecond)
	f.m.mu.Lock()
	f.m.block = make(chan struct{})
	f.m.mu.Unlock()
	write(t, filepath.Join(f.p.Root, "main.tex"), "l1\nchanged\nl3\nl4\n")
	bd := f.next(t, 3*time.Second, isBuild).Data.(BuildData)
	f.next(t, 3*time.Second, func(e Event) bool {
		return e.Type == "status" && e.Data.(StatusData).State == "idle"
	})
	for _, e := range f.all {
		if isChanges(e) {
			t.Fatalf("changes before the mapper finished: %+v", e)
		}
	}
	close(f.m.block)
	cd := f.next(t, 3*time.Second, isChanges).Data.(ChangesData)
	if cd.Version != bd.Version {
		t.Fatalf("changes version %d, build version %d", cd.Version, bd.Version)
	}
}

// TestForwardBudget: a build with many changed ranges makes at most 40
// SyncTeX samples in all, at most 4 at a time.
func TestForwardBudget(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	mainPath := filepath.Join(f.p.Root, "main.tex")
	var a, b strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&a, "x%d\n", i)
		if i%2 == 0 {
			fmt.Fprintf(&b, "y%d\n", i) // every other line changes: 100 ranges
		} else {
			fmt.Fprintf(&b, "x%d\n", i)
		}
	}
	write(t, mainPath, a.String())
	f.next(t, 3*time.Second, isChanges)
	f.drain(300 * time.Millisecond)
	f.m.mu.Lock()
	before := len(f.m.files)
	f.m.mu.Unlock()
	write(t, mainPath, b.String())
	cd := f.next(t, 5*time.Second, isChanges).Data.(ChangesData)
	f.m.mu.Lock()
	calls, maxAct := len(f.m.files)-before, f.m.maxAct
	f.m.mu.Unlock()
	if calls != maxSamplesPerBuild || maxSamplesPerBuild > 40 {
		t.Fatalf("%d Forward calls for 100 one-line ranges, want %d (<= 40)", calls, maxSamplesPerBuild)
	}
	if maxAct > forwardWorkers || forwardWorkers > 4 {
		t.Fatalf("%d Forward calls ran at once, want <= %d", maxAct, forwardWorkers)
	}
	if len(cd.Boxes) != calls || cd.Boxes[0].Y != 1 || cd.Boxes[1].Y != 3 {
		t.Fatalf("boxes = %+v", cd.Boxes)
	}
}

// TestScanSkipsAndCaps: dependency and dot directories are not walked, and
// a huge tree stops at the file cap with a warning in the status.
func TestScanSkipsAndCaps(t *testing.T) {
	old := maxScanFiles
	maxScanFiles = 30
	t.Cleanup(func() { maxScanFiles = old })

	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	for _, d := range []string{"node_modules", ".venv"} {
		write2(t, filepath.Join(f.p.Root, d, "pkg", "x.tex"), "dep\n")
	}
	stats, truncated := f.s.scan()
	if truncated {
		t.Fatal("small tree reported as truncated")
	}
	for rel := range stats {
		if strings.HasPrefix(rel, "node_modules/") || strings.HasPrefix(rel, ".") {
			t.Fatalf("scan walked %s", rel)
		}
	}
	for i := 0; i < 40; i++ {
		write2(t, filepath.Join(f.p.Root, "zz", fmt.Sprintf("f%02d.txt", i)), "")
	}
	if _, truncated := f.s.scan(); !truncated {
		t.Fatal("scan of more than maxScanFiles entries not truncated")
	}
	e := f.next(t, 3*time.Second, func(e Event) bool {
		return e.Type == "status" && e.Data.(StatusData).Warning != ""
	})
	if w := e.Data.(StatusData).Warning; !strings.Contains(w, "30") {
		t.Fatalf("warning = %q", w)
	}
}

func TestPollInterval(t *testing.T) {
	cases := []struct{ scan, want time.Duration }{
		{0, 150 * time.Millisecond},
		{10 * time.Millisecond, 150 * time.Millisecond},
		{40 * time.Millisecond, 400 * time.Millisecond},
		{time.Second, 10 * time.Second},
	}
	for _, c := range cases {
		if got := pollEvery(c.scan); got != c.want {
			t.Errorf("pollEvery(%v) = %v, want %v", c.scan, got, c.want)
		}
	}
}

func write2(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, path, s)
}

// TestScanCapKeepsMain: when the walk is cut off before reaching the main
// file (walk order is lexical), the main file is still watched.
func TestScanCapKeepsMain(t *testing.T) {
	old := maxScanFiles
	maxScanFiles = 30
	t.Cleanup(func() { maxScanFiles = old })

	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	for i := 0; i < 40; i++ {
		write2(t, filepath.Join(f.p.Root, "aa", fmt.Sprintf("f%02d.txt", i)), "")
	}
	stats, truncated := f.s.scan()
	if !truncated {
		t.Fatal("scan not truncated")
	}
	rel, err := f.p.Rel(f.p.Main)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stats[rel]; !ok {
		t.Fatalf("main file %s not watched after truncated scan: %v", rel, stats)
	}
}

func TestChangesSince(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	v1 := f.next(t, 3*time.Second, isBuild).Data.(BuildData).Version
	f.s.Hint(filepath.Join(f.p.Root, "main.tex"))
	write(t, filepath.Join(f.p.Root, "main.tex"), "l1\nclaude\nl3\nl4\n")
	f.next(t, 3*time.Second, isChanges)
	write(t, filepath.Join(f.p.Root, "chap", "intro.tex"), "i1\ni2\nI3\n")
	f.next(t, 3*time.Second, isChanges)

	ch, v, ok := f.s.ChangesSince(context.Background(), v1)
	if !ok || v != v1+2 {
		t.Fatalf("ok=%v v=%d, want v=%d", ok, v, v1+2)
	}
	got := map[string]string{}
	for _, c := range ch {
		if c.By != "other" || c.Version != v {
			t.Fatalf("change %+v: want by other, version %d", c, v)
		}
		got[c.File] = fmt.Sprint(c.Boxes)
	}
	want := map[string]string{
		"main.tex":       fmt.Sprint([]synctex.Box{{Page: 1, Y: 2, H: 1}}),
		"chap/intro.tex": fmt.Sprint([]synctex.Box{{Page: 1, Y: 3, H: 1}}),
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
	if ch, _, ok := f.s.ChangesSince(context.Background(), v); !ok || len(ch) != 0 {
		t.Fatalf("since current: ok=%v changes=%v", ok, ch)
	}
	if _, _, ok := f.s.ChangesSince(context.Background(), 999); ok {
		t.Fatal("unknown version reported ok")
	}
}

func TestPending(t *testing.T) {
	f := setup(t, &fakeBuilder{}, "")
	f.next(t, 3*time.Second, isBuild)
	f.drain(100 * time.Millisecond)
	if f.s.Pending() {
		t.Fatal("pending right after a build")
	}
	write(t, filepath.Join(f.p.Root, "chap", "intro.tex"), "i1\nnew\ni3\n")
	if !f.s.Pending() {
		t.Fatal("an unbuilt edit is not pending")
	}
	f.next(t, 3*time.Second, isChanges)
	f.drain(100 * time.Millisecond)
	if f.s.Pending() {
		t.Fatal("still pending after the edit was built")
	}
}

// installedBuilder is a fakeBuilder that reports which engines exist.
type installedBuilder struct {
	*fakeBuilder
	have []string
}

func (b installedBuilder) Installed() []string { return b.have }

func TestMissingEngines(t *testing.T) {
	// The default (pdflatex) is missing: another installed engine is used,
	// with a note.
	var fb *fakeBuilder
	t.Run("default falls back", func(t *testing.T) {
		fb = &fakeBuilder{}
		f := setupWith(t, installedBuilder{fb, []string{"xelatex", "lualatex"}}, "")
		d := f.next(t, 3*time.Second, isBuild).Data.(BuildData)
		if d.Engine != "xelatex" || !strings.Contains(d.Note, "pdflatex is not installed; using xelatex") || len(d.Installed) != 2 {
			t.Fatalf("fallback: %+v", d)
		}
	})
	// The document asks for a missing engine: no build with another one.
	t.Run("document engine missing", func(t *testing.T) {
		fb = &fakeBuilder{}
		f := setupWith(t, installedBuilder{fb, []string{"pdflatex"}}, "")
		write(t, filepath.Join(f.p.Root, "main.tex"), "% !TEX program = xelatex\nl1\n")
		for {
			d := f.next(t, 3*time.Second, isBuild).Data.(BuildData)
			if d.Engine != "xelatex" {
				continue // the first build, before the edit
			}
			if d.OK || len(d.Problems) != 1 || !strings.Contains(d.Problems[0].Msg, "xelatex is not installed (chosen by the % !TEX program line of main.tex). Installed: pdflatex") {
				t.Fatalf("missing magic engine: %+v", d)
			}
			break
		}
		for _, c := range fb.Calls() {
			if c.engine == "xelatex" {
				t.Fatal("built with a missing engine")
			}
		}
	})
	// None at all: the no-LaTeX state.
	t.Run("none installed", func(t *testing.T) {
		f := setupWith(t, installedBuilder{&fakeBuilder{}, nil}, "")
		f.next(t, 3*time.Second, func(e Event) bool {
			return e.Type == "status" && e.Data.(StatusData).State == "nolatex"
		})
	})
}
