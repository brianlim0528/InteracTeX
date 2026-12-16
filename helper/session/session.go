// Package session watches a project's sources, rebuilds on change (debounced,
// one build at a time) and reports builds and changed PDF regions as events.
package session

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/compile"
	"github.com/brianlim0528/InteracTeX/helper/edit"
	"github.com/brianlim0528/InteracTeX/helper/project"
	"github.com/brianlim0528/InteracTeX/helper/synctex"
)

const (
	pollInterval = 150 * time.Millisecond // minimum; see pollEvery
	debounce     = 300 * time.Millisecond
	hintWindow   = 10 * time.Second
	subBuffer    = 256

	// maxSamplesPerBuild caps SyncTeX invocations (synctex.Samples) when
	// mapping one build's changes; forwardWorkers run them in parallel.
	maxSamplesPerBuild = 40
	// maxSnaps is how many past versions ChangesSince can compare against.
	maxSnaps       = 30
	forwardWorkers = 4
)

// maxScanFiles caps the entries one poll walks, so a main file in a huge
// folder (Documents, Desktop) cannot make polling expensive. A var for tests.
var maxScanFiles = 5000

// pollEvery returns the poll interval after a scan that took d: at least
// 150 ms, and never more than a tenth of the time spent scanning.
func pollEvery(d time.Duration) time.Duration {
	return max(pollInterval, 10*d)
}

// Event is sent to subscribers. Type is "status", "build" or "changes";
// Data is StatusData, BuildData or ChangesData respectively.
type Event struct {
	Type string
	Data any
}

// StatusData: State is "compiling", "idle" or "nolatex". Warning, if set,
// is a standing notice for the user (for example a truncated file scan).
type StatusData struct {
	State   string `json:"state"`
	Warning string `json:"warning,omitempty"`
}

// BuildData reports a finished build. Version is the version of the PDF now
// served (unchanged after a failed build).
type BuildData struct {
	OK       bool              `json:"ok"`
	Version  int               `json:"version"`
	Engine   string            `json:"engine"`
	Problems []compile.Problem `json:"problems"`
	// Installed lists the engines found on PATH (the toolbar marks the
	// others); nil when the builder cannot tell.
	Installed []string `json:"installed,omitempty"`
	// Note explains a substitution, e.g. the default engine is missing and
	// another installed one was used.
	Note string `json:"note,omitempty"`
}

// ChangesData lists PDF regions changed in one source file by the last
// successful build. By is "claude" (hinted by the mod) or "other". Version
// is the PDF version the boxes belong to.
type ChangesData struct {
	File    string        `json:"file"`
	Boxes   []synctex.Box `json:"boxes"`
	By      string        `json:"by"`
	Version int           `json:"version"`
}

// installer is a Builder that can say which engines are installed
// (compile.Runner can).
type installer interface{ Installed() []string }

// Builder compiles a project (compile.Runner).
type Builder interface {
	Build(ctx context.Context, p project.Project, engine string) compile.Result
}

// Mapper maps source lines to PDF boxes (synctex.Bridge).
type Mapper interface {
	Forward(ctx context.Context, p project.Project, pdf, relFile string, lines edit.LineRange) ([]synctex.Box, error)
}

type fileStat struct {
	mod  time.Time
	size int64
}

// Session is one watched project. Create with New, then call Run.
type Session struct {
	p       project.Project
	builder Builder
	mapper  Mapper
	setting string
	kick    chan struct{}
	keptDir string // temp dir holding the last good PDF + synctex file

	mu        sync.Mutex
	override  string
	hints     map[string]time.Time
	subs      map[chan Event]struct{}
	state     string
	warning   string
	files     []string // watched sources, project-relative, from the last poll
	lastBuild *BuildData
	pdfPath   string
	pdfData   []byte
	version   int
	snap      map[string][]string // last successfully built text of each .tex
	// snaps keeps the built text per PDF version (the last maxSnaps versions), so
	// the viewer can ask what changed since a version it showed (ChangesSince).
	snaps map[int]map[string][]string
}

// New creates a session. settingEngine is the plugin setting (any case).
func New(p project.Project, builder Builder, mapper Mapper, settingEngine string) *Session {
	return &Session{
		p:       p,
		builder: builder,
		mapper:  mapper,
		setting: strings.ToLower(strings.TrimSpace(settingEngine)),
		kick:    make(chan struct{}, 1),
		hints:   map[string]time.Time{},
		subs:    map[chan Event]struct{}{},
		state:   "idle",
	}
}

// Project returns the session's project.
func (s *Session) Project() project.Project { return s.p }

// Files returns the watched source files (project-relative, sorted) seen by
// the last poll.
func (s *Session) Files() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.files...)
}

// PDF returns the path of the last good PDF (for SyncTeX) and its version
// (0 before the first good build).
func (s *Session) PDF() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pdfPath, s.version
}

// PDFData returns the bytes of the last good PDF, kept in memory so a later
// failed build that deletes or truncates the file cannot affect the viewer.
func (s *Session) PDFData() ([]byte, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pdfData, s.version
}

// SetEngine sets the toolbar engine choice (any case) and triggers a build.
// Callers validate the name; an invalid one falls through to the next
// precedence level.
func (s *Session) SetEngine(name string) {
	s.mu.Lock()
	s.override = strings.ToLower(strings.TrimSpace(name))
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Hint marks file (absolute or project-relative) as just edited by Claude:
// the next changes for it within 10 s are reported with By "claude".
func (s *Session) Hint(file string) {
	rel, err := s.p.Rel(file)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.hints[rel] = time.Now()
	s.mu.Unlock()
}

// Subscribe returns a channel of events, primed with the current status and
// the last build (if any), and a function to unsubscribe. A subscriber that
// falls more than 256 events behind loses events.
func (s *Session) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, subBuffer)
	s.mu.Lock()
	ch <- Event{"status", StatusData{s.state, s.warning}}
	if s.lastBuild != nil {
		ch <- Event{"build", *s.lastBuild}
	}
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subs, ch)
			s.mu.Unlock()
		})
	}
}

func (s *Session) emitLocked(e Event) {
	for ch := range s.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

func (s *Session) emit(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(e)
}

func (s *Session) setState(state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
	s.emitLocked(Event{"status", StatusData{state, s.warning}})
}

// Run watches and builds until ctx is cancelled. It builds once at start.
// Changes are polled every 150 ms (longer for slow scans, see pollEvery) and
// debounced 300 ms; only one build runs at a time and changes during a
// build queue exactly one more.
func (s *Session) Run(ctx context.Context) {
	sweepStale(os.TempDir())
	// The folder name carries the process id, so a later helper can tell a
	// folder left by one that was killed (its deferred cleanup never ran).
	if dir, err := os.MkdirTemp("", fmt.Sprintf("interactex-%d-*", os.Getpid())); err == nil {
		s.keptDir = dir
		defer os.RemoveAll(dir)
	}
	stats, interval := s.poll()
	s.mu.Lock()
	s.snap = s.readSources(stats)
	s.mu.Unlock()

	dirty := true
	var lastChange time.Time // zero: build immediately
	building := false
	done := make(chan struct{}, 1)
	tick := time.NewTimer(interval)
	defer tick.Stop()

	for {
		if dirty && !building && time.Since(lastChange) >= debounce {
			dirty, building = false, true
			go func() {
				s.build(ctx)
				done <- struct{}{}
			}()
		}
		select {
		case <-ctx.Done():
			if building {
				<-done
			}
			return
		case <-done:
			building = false
		case <-s.kick:
			dirty, lastChange = true, time.Time{}
		case <-tick.C:
			cur, next := s.poll()
			if !sameStats(cur, stats) {
				stats, dirty, lastChange = cur, true, time.Now()
			}
			tick.Reset(next)
		}
	}
}

// poll scans, sets or clears the truncated-scan warning, and returns the
// stats and the interval to wait before the next poll.
func (s *Session) poll() (map[string]fileStat, time.Duration) {
	t0 := time.Now()
	stats, truncated := s.scan()
	next := pollEvery(time.Since(t0))
	warning := ""
	if truncated {
		warning = fmt.Sprintf("This folder holds more than %d files, so texview watches only the first %d. "+
			"Move the document into its own folder.", maxScanFiles, maxScanFiles)
	}
	files := make([]string, 0, len(stats))
	for rel := range stats {
		files = append(files, rel)
	}
	sort.Strings(files)
	s.mu.Lock()
	if warning != s.warning {
		s.warning = warning
		s.emitLocked(Event{"status", StatusData{s.state, warning}})
	}
	s.files = files
	s.mu.Unlock()
	return stats, next
}

func watched(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".tex", ".bib", ".sty", ".cls":
		return true
	}
	return false
}

// scan returns mtime and size of every watched file under Root, keyed by
// project-relative path, skipping dot directories and node_modules. It stops
// after maxScanFiles entries and then reports truncated.
func (s *Session) scan() (out map[string]fileStat, truncated bool) {
	out = map[string]fileStat{}
	root := s.p.Root
	seen := 0
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != root {
			if seen++; seen > maxScanFiles {
				truncated = true
				return fs.SkipAll
			}
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !watched(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if rel, err := s.p.Rel(path); err == nil {
			out[rel] = fileStat{info.ModTime(), info.Size()}
		}
		return nil
	})
	if truncated {
		// The walk may have stopped before reaching the files that matter;
		// always watch the main file and every file of the last good build.
		rels := []string{}
		if rel, err := s.p.Rel(s.p.Main); err == nil {
			rels = append(rels, rel)
		}
		s.mu.Lock()
		for rel := range s.snap {
			rels = append(rels, rel)
		}
		s.mu.Unlock()
		for _, rel := range rels {
			if _, ok := out[rel]; ok {
				continue
			}
			abs, err := s.p.Abs(rel)
			if err != nil {
				continue
			}
			if info, err := os.Stat(abs); err == nil && !info.IsDir() {
				out[rel] = fileStat{info.ModTime(), info.Size()}
			}
		}
	}
	return out, truncated
}

func sameStats(a, b map[string]fileStat) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || !v.mod.Equal(w.mod) || v.size != w.size {
			return false
		}
	}
	return true
}

// readSources reads the lines of every .tex file in stats.
func (s *Session) readSources(stats map[string]fileStat) map[string][]string {
	out := map[string][]string{}
	for rel := range stats {
		if !strings.EqualFold(filepath.Ext(rel), ".tex") {
			continue
		}
		abs, err := s.p.Abs(rel)
		if err != nil {
			continue
		}
		b, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		out[rel], _ = edit.SplitLines(b)
	}
	return out
}

func (s *Session) build(ctx context.Context) {
	start := time.Now()
	stats, _ := s.scan()
	cur := s.readSources(stats)
	mainSrc, _ := os.ReadFile(s.p.Main)

	s.mu.Lock()
	override, setting := s.override, s.setting
	s.mu.Unlock()
	magic := project.EngineFromMagic(mainSrc)
	engine := project.ChooseEngine(override, magic, setting)

	// Which engines are installed decides what happens to a missing one.
	var installed []string
	note := ""
	if in, ok := s.builder.(installer); ok {
		installed = in.Installed()
		if len(installed) == 0 {
			s.finish(BuildData{Engine: engine, Problems: []compile.Problem{{Msg: "no LaTeX engine (pdflatex, xelatex, lualatex) was found: install MiKTeX or TeX Live"}}}, "nolatex")
			return
		}
		if !slices.Contains(installed, engine) {
			if engine == override || engine == magic {
				// Asked for by the toolbar or the document itself: another
				// engine would likely fail on it (fontspec needs xelatex or
				// lualatex), so say what is missing and keep the last PDF.
				src := "the toolbar"
				if engine == magic && engine != override {
					src = "the % !TEX program line of " + filepath.Base(s.p.Main)
				}
				s.mu.Lock()
				v := s.version
				s.mu.Unlock()
				s.finish(BuildData{Version: v, Engine: engine, Installed: installed, Problems: []compile.Problem{{
					Msg: fmt.Sprintf("%s is not installed (chosen by %s). Installed: %s. Install %s with your LaTeX distribution, or pick another engine.",
						engine, src, strings.Join(installed, ", "), engine),
				}}}, "idle")
				return
			}
			// Only the setting or the built-in default: use one that works.
			note = fmt.Sprintf("%s is not installed; using %s.", engine, installed[0])
			engine = installed[0]
		}
	}

	s.setState("compiling")
	res := s.builder.Build(ctx, s.p, engine)
	if ctx.Err() != nil {
		return
	}
	if res.NoLatex {
		s.finish(BuildData{Engine: engine, Installed: installed, Problems: res.Problems}, "nolatex")
		return
	}
	var data []byte
	if res.OK {
		var err error
		if data, err = os.ReadFile(res.PDF); err != nil {
			res.OK = false
			res.Problems = append(res.Problems, compile.Problem{Msg: "cannot read PDF: " + err.Error()})
		}
	}
	if !res.OK {
		s.mu.Lock()
		v := s.version
		s.mu.Unlock()
		s.finish(BuildData{Version: v, Engine: engine, Installed: installed, Note: note, Problems: res.Problems}, "idle")
		return
	}

	s.mu.Lock()
	next := s.version + 1
	s.mu.Unlock()
	pdfPath := s.keep(res.PDF, data, next)

	s.mu.Lock()
	s.version = next
	s.pdfPath, s.pdfData = pdfPath, data
	old := s.snap
	// Unchanged files share the previous snapshot's lines, so the kept
	// versions cost memory only for what changed.
	for rel, lines := range cur {
		if o, ok := old[rel]; ok && slices.Equal(o, lines) {
			cur[rel] = o
		}
	}
	s.snap = cur
	v := s.version
	if s.snaps == nil {
		s.snaps = map[int]map[string][]string{}
	}
	s.snaps[v] = cur
	delete(s.snaps, v-maxSnaps)
	s.mu.Unlock()

	// The viewer reloads on the build event; SyncTeX is slow (a process per
	// sample), so the highlights follow once mapped, tagged with version v.
	s.finish(BuildData{OK: true, Version: v, Engine: engine, Installed: installed, Note: note, Problems: res.Problems}, "idle")
	changes := s.diff(ctx, old, cur, pdfPath, func(rel string) string { return s.claimHint(rel, start) })
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	for _, c := range changes {
		c.Version = v
		s.emitLocked(Event{"changes", c})
	}
	s.mu.Unlock()
}

// finish records and emits the build event, then the state.
func (s *Session) finish(bd BuildData, state string) {
	if bd.Problems == nil {
		bd.Problems = []compile.Problem{}
	}
	s.mu.Lock()
	s.lastBuild = &bd
	s.emitLocked(Event{"build", bd})
	s.mu.Unlock()
	s.setState(state)
}

type forwardJob struct {
	rel   string
	r     edit.LineRange
	boxes []synctex.Box
}

// diff maps the changed lines of every .tex file to PDF boxes. It spends at
// most maxSamplesPerBuild SyncTeX samples (ranges past the budget get no
// box) and runs forwardWorkers mappings at a time.
func (s *Session) diff(ctx context.Context, old, cur map[string][]string, pdf string, by func(rel string) string) []ChangesData {
	files := make([]string, 0, len(cur))
	for rel := range cur {
		files = append(files, rel)
	}
	sort.Strings(files)

	type fileChanges struct {
		rel, by string
		jobs    []int // indexes into jobs
	}
	var changed []fileChanges
	var jobs []forwardJob
	budget := maxSamplesPerBuild
	for _, rel := range files {
		prev, had := old[rel]
		if had && slices.Equal(prev, cur[rel]) {
			continue
		}
		fc := fileChanges{rel: rel, by: by(rel)}
		for _, r := range edit.ChangedRanges(prev, cur[rel]) {
			if n := synctex.Samples(r); n <= budget {
				budget -= n
				fc.jobs = append(fc.jobs, len(jobs))
				jobs = append(jobs, forwardJob{rel: rel, r: r})
			}
		}
		changed = append(changed, fc)
	}

	sem := make(chan struct{}, forwardWorkers)
	var wg sync.WaitGroup
	for i := range jobs {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(j *forwardJob) {
			defer func() { <-sem; wg.Done() }()
			if bs, err := s.mapper.Forward(ctx, s.p, pdf, j.rel, j.r); err == nil {
				j.boxes = bs
			}
		}(&jobs[i])
	}
	wg.Wait()

	var out []ChangesData
	for _, fc := range changed {
		var boxes []synctex.Box
		for _, i := range fc.jobs {
			boxes = append(boxes, jobs[i].boxes...)
		}
		if len(boxes) > 0 {
			out = append(out, ChangesData{File: fc.rel, Boxes: boxes, By: fc.by})
		}
	}
	return out
}

// claimHint returns "claude" if rel was hinted within hintWindow of start,
// else "other", and consumes the hint.
func (s *Session) claimHint(rel string, start time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.hints[rel]
	if !ok {
		return "other"
	}
	delete(s.hints, rel)
	if d := start.Sub(h); d <= hintWindow && d >= -hintWindow {
		return "claude"
	}
	return "other"
}

// keep copies a good build's PDF and its synctex file into keptDir/v<N> and
// returns the kept PDF path, so SyncTeX keeps answering for the PDF the
// viewer shows even after a failed or running build rewrites the project's
// synctex file. Synctex input paths are recorded absolute (MiKTeX) or
// resolved against Root by the caller, so the copy's location is harmless.
// Falls back to the project's own PDF if the copy cannot be made.
func (s *Session) keep(pdf string, data []byte, version int) string {
	if s.keptDir == "" {
		return pdf
	}
	dir := filepath.Join(s.keptDir, fmt.Sprintf("v%d", version))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return pdf
	}
	kept := filepath.Join(dir, filepath.Base(pdf))
	if err := os.WriteFile(kept, data, 0o600); err != nil {
		return pdf
	}
	stem := strings.TrimSuffix(pdf, filepath.Ext(pdf))
	for _, ext := range []string{".synctex.gz", ".synctex"} {
		if b, err := os.ReadFile(stem + ext); err == nil {
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(stem)+ext), b, 0o600); err != nil {
				return pdf
			}
			break
		}
	}
	// Keep the previous version too: a reverse search may still be using it.
	os.RemoveAll(filepath.Join(s.keptDir, fmt.Sprintf("v%d", version-2)))
	return kept
}

// ChangesSince maps everything that changed in the sources between PDF
// version since and the current one to boxes in the current PDF (By
// "other": no one's edit is singled out). It returns the current version
// the boxes belong to; ok is false if since is too old to compare with.
func (s *Session) ChangesSince(ctx context.Context, since int) (changes []ChangesData, version int, ok bool) {
	s.mu.Lock()
	old, had := s.snaps[since]
	cur, pdf, v := s.snap, s.pdfPath, s.version
	s.mu.Unlock()
	if !had || pdf == "" {
		return nil, v, false
	}
	if since == v {
		return []ChangesData{}, v, true
	}
	changes = s.diff(ctx, old, cur, pdf, func(string) string { return "other" })
	for i := range changes {
		changes[i].Version = v
	}
	if changes == nil {
		changes = []ChangesData{}
	}
	return changes, v, true
}

// Pending reports whether the PDF may not show the sources yet: a build is
// running, or the .tex files on disk differ from the last good build (an
// edit not built yet, or a build that failed).
func (s *Session) Pending() bool {
	s.mu.Lock()
	state, snap := s.state, s.snap
	s.mu.Unlock()
	if state == "compiling" {
		return true
	}
	stats, _ := s.scan()
	cur := s.readSources(stats)
	if len(cur) != len(snap) {
		return true
	}
	for rel, lines := range cur {
		if old, ok := snap[rel]; !ok || !slices.Equal(old, lines) {
			return true
		}
	}
	return false
}
