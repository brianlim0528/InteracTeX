// Package server is the helper's HTTP API: viewer files, the PDF, an SSE
// event stream, reverse search and guarded saves. It listens only where
// main tells it to (127.0.0.1) and requires a per-run secret on every route.
package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/edit"
	"github.com/brianlim0528/InteracTeX/helper/pick"
	"github.com/brianlim0528/InteracTeX/helper/project"
	"github.com/brianlim0528/InteracTeX/helper/session"
	"github.com/brianlim0528/InteracTeX/helper/synctex"
	"github.com/brianlim0528/InteracTeX/helper/web"
)

const (
	cookiePrefix = "texview_"
	tokenHeader  = "X-Texview-Token"
	maxBody      = 1 << 20
	contextN     = 2 // read-only lines shown above and below the block
)

type server struct {
	cur      atomic.Pointer[session.Session]
	switchTo Switcher
	swMu     sync.Mutex                    // one file dialog at a time
	gen      atomic.Int64                  // bumped on every switch; SSE clients reload on a change
	genCh    atomic.Pointer[chan struct{}] // closed on a switch, ending old streams
	b        synctex.Bridge
	pages    *pages
	token    string
	secret   string

	mu         sync.Mutex
	openedOnce bool
	links      map[string]bool // one-time links minted by /link (another browser)
}

// New returns the API handler. token is the per-run token: it is accepted
// once at /open?t=<token> (which sets the session cookie) and always in the
// X-Texview-Token header (used by the mod).
// Switcher replaces the running session with one for another main file (the
// old one is stopped); nil disables switching.
type Switcher func(main string) (*session.Session, error)

// Options are New's optional settings.
type Options struct {
	// Switch replaces the session with one for another main file (nil: the
	// folder button is refused).
	Switch Switcher
	// IdleExit, when above zero, calls OnIdle once no viewer page has been
	// connected for that long (a viewer Claude opened by itself). /idle
	// changes it later.
	IdleExit time.Duration
	OnIdle   func()
}

func New(s *session.Session, b synctex.Bridge, token string, opts Options) http.Handler {
	sv := &server{b: b, token: token, secret: randomHex(32), switchTo: opts.Switch, pages: newPages(opts.IdleExit)}
	if opts.OnIdle != nil {
		go sv.pages.watchIdle(15*time.Second, opts.OnIdle)
	}
	sv.cur.Store(s)
	sv.links = map[string]bool{}
	ch := make(chan struct{})
	sv.genCh.Store(&ch)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /open", sv.open)

	static, _ := fs.Sub(web.FS, ".")
	files := http.FileServer(http.FS(static))
	authed := http.NewServeMux()
	authed.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, static, "index.html")
	})
	authed.Handle("GET /static/", http.StripPrefix("/static/", files))
	authed.HandleFunc("GET /pdf", sv.pdf)
	authed.HandleFunc("GET /events", sv.events)
	authed.HandleFunc("POST /reverse", sv.reverse)
	authed.HandleFunc("POST /block", sv.block)
	authed.HandleFunc("POST /save", sv.save)
	authed.HandleFunc("GET /files", sv.files)
	authed.HandleFunc("POST /file", sv.file)
	authed.HandleFunc("POST /forward", sv.forward)
	authed.HandleFunc("POST /since", sv.since)
	authed.HandleFunc("POST /track", sv.track)
	authed.HandleFunc("POST /engine", sv.engine)
	authed.HandleFunc("POST /hint", sv.hint)
	authed.HandleFunc("POST /pick", sv.pick)
	authed.HandleFunc("POST /link", sv.link)
	authed.HandleFunc("POST /browser", sv.browser)
	authed.HandleFunc("POST /unapplied", sv.unapplied)
	authed.HandleFunc("GET /status", sv.statusRoute)
	authed.HandleFunc("POST /idle", sv.idle)
	authed.HandleFunc("POST /flash-apply", sv.flashApply)
	authed.HandleFunc("POST /save-pdf", sv.savePDF)
	authed.HandleFunc("POST /switch", sv.switchRoute)
	mux.Handle("/", sv.auth(authed))
	return hostCheck(mux)
}

// localPort is the port the request arrived on ("" if unknown).
func localPort(r *http.Request) string {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return ""
	}
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return ""
	}
	return port
}

// cookieName is per port: browsers scope cookies by host, not port, so two
// helpers on 127.0.0.1 must not share one cookie name.
func cookieName(r *http.Request) string {
	return cookiePrefix + localPort(r)
}

// hostCheck rejects requests whose Host is not 127.0.0.1:<port> or
// localhost:<port> for the port they arrived on (DNS-rebinding hardening).
func hostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		port := localPort(r)
		if port == "" || (r.Host != "127.0.0.1:"+port && r.Host != "localhost:"+port) {
			jsonError(w, http.StatusForbidden, "bad host")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (sv *server) hasCookie(r *http.Request) bool {
	c, err := r.Cookie(cookieName(r))
	return err == nil && equal(c.Value, sv.secret)
}

func (sv *server) authorized(r *http.Request) bool {
	if h := r.Header.Get(tokenHeader); h != "" && equal(h, sv.token) {
		return true
	}
	return sv.hasCookie(r)
}

// auth rejects requests without the cookie or token header, and
// state-changing requests from another origin (other localhost ports are
// "same-site", so SameSite=Strict alone does not stop them).
func (sv *server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sv.authorized(r) {
			jsonError(w, http.StatusForbidden, "forbidden")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				jsonError(w, http.StatusForbidden, "cross-origin request")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// open is the one-time bootstrap: the token sets an HttpOnly cookie and is
// then spent. A browser that already holds the cookie may reopen the URL.
func (sv *server) open(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("t")
	sv.mu.Lock()
	minted := t != "" && sv.links[t]
	delete(sv.links, t) // a minted link works once
	sv.mu.Unlock()
	if !minted && !equal(t, sv.token) {
		jsonError(w, http.StatusForbidden, "bad token")
		return
	}
	sv.mu.Lock()
	first := minted || !sv.openedOnce
	if !minted {
		sv.openedOnce = true
	}
	sv.mu.Unlock()
	if !first && !sv.hasCookie(r) {
		jsonError(w, http.StatusForbidden, "token already used")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName(r),
		Value:    sv.secret,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusFound)
}

func (sv *server) pdf(w http.ResponseWriter, r *http.Request) {
	// ?v is only a cache-buster: the latest good PDF is always served, and
	// X-Texview-Version says which version these bytes are.
	data, v := sv.sess().PDFData()
	if data == nil {
		jsonError(w, http.StatusNotFound, "no PDF yet")
		return
	}
	w.Header().Set("X-Texview-Version", fmt.Sprint(v))
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

func (sv *server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		jsonError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	ended := *sv.genCh.Load()
	id, pg := sv.pages.add()
	defer sv.pages.remove(id)
	ch, cancel := sv.sess().Subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	// Which session this stream belongs to: a viewer that sees the number
	// change (after a switch, on reconnect) reloads.
	// page: this connection's id, for /unapplied.
	fmt.Fprintf(w, "event: session\ndata: {\"gen\":%d,\"page\":%q}\n\n", sv.gen.Load(), id)
	fl.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ended: // switched to another main file; the client reconnects
			return
		case n := <-pg.others:
			fmt.Fprintf(w, "event: othersUnapplied\ndata: {\"n\":%d}\n\n", n)
		case <-pg.poke:
			fmt.Fprint(w, "event: flashApply\ndata: {}\n\n")
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		case e := <-ch:
			data, err := json.Marshal(e.Data)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data)
		}
		fl.Flush()
	}
}

// editable resolves a client-supplied project-relative (or absolute) path
// to an absolute path inside the project, limited to LaTeX sources.
func (sv *server) editable(file string) (string, string, error) {
	p := sv.sess().Project()
	abs, err := p.Abs(file)
	if err != nil {
		return "", "", err
	}
	rel, err := p.Rel(abs)
	if err != nil {
		return "", "", err
	}
	switch strings.ToLower(filepath.Ext(abs)) {
	case ".tex", ".bib", ".sty", ".cls":
		return abs, rel, nil
	}
	return "", "", project.ErrOutside
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(v); err != nil {
		jsonError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return false
	}
	return true
}

type blockJSON struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

type ctxLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

type reverseResp struct {
	File   string    `json:"file"`
	Line   int       `json:"line"`
	Block  blockJSON `json:"block"`
	Before []string  `json:"before"`
	After  []string  `json:"after"`
	// Prev / Next: the nearest non-blank line above / below the block (nil
	// at the start / end of the file), for the popup's ▲ / ▼ rows.
	Prev *ctxLine `json:"prev"`
	Next *ctxLine `json:"next"`
}

func (sv *server) reverse(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Page int     `json:"page"`
		X    float64 `json:"x"`
		Y    float64 `json:"y"`
	}
	if !decode(w, r, &req) {
		return
	}
	pdf, _ := sv.sess().PDF()
	if pdf == "" {
		jsonError(w, http.StatusServiceUnavailable, "no PDF yet")
		return
	}
	p := sv.sess().Project()
	rel, line, err := sv.b.Reverse(r.Context(), p, pdf, req.Page, req.X, req.Y)
	switch {
	case errors.Is(err, project.ErrOutside):
		jsonError(w, http.StatusForbidden, "source is outside the project")
		return
	case err != nil:
		jsonError(w, http.StatusNotFound, "no source found at that point")
		return
	}
	sv.writeBlock(w, rel, line)
}

// block is /reverse without SyncTeX: the edit block around file:line (used
// by the problem list).
func (sv *server) block(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File string `json:"file"`
		Line int    `json:"line"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Line < 1 {
		jsonError(w, http.StatusBadRequest, "invalid line")
		return
	}
	sv.writeBlock(w, req.File, req.Line)
}

// writeBlock answers with the edit block around line of file.
func (sv *server) writeBlock(w http.ResponseWriter, file string, line int) {
	abs, rel, err := sv.editable(file)
	if err != nil {
		jsonError(w, http.StatusForbidden, "source is not an editable project file")
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		jsonError(w, http.StatusNotFound, "cannot read source")
		return
	}
	lines, _ := edit.SplitLines(data)
	if len(lines) == 0 {
		lines = []string{""}
	}
	if line > len(lines) {
		line = len(lines)
	}
	writeJSON(w, http.StatusOK, blockResp(rel, lines, edit.BlockAt(lines, line), line))
}

// blockResp describes range b of lines (End = Start-1 for an empty range)
// with its context, for the popup.
func blockResp(rel string, lines []string, b edit.LineRange, line int) reverseResp {
	resp := reverseResp{
		File:   rel,
		Line:   line,
		Block:  blockJSON{b.Start, b.End, strings.Join(lines[b.Start-1:b.End], "\n")},
		Before: append([]string{}, lines[max(0, b.Start-1-contextN):b.Start-1]...),
		After:  append([]string{}, lines[b.End:min(len(lines), b.End+contextN)]...),
	}
	for i := b.Start - 2; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			resp.Prev = &ctxLine{i + 1, lines[i]}
			break
		}
	}
	for i := b.End; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			resp.Next = &ctxLine{i + 1, lines[i]}
			break
		}
	}
	return resp
}

// track follows the popup's block across a change of its file: given the
// file as the popup last saw it (old) and the block's range in it, it
// answers with where that block is now, its current text, and whether that
// text changed (touched) or was deleted (gone). full is the file now: the
// popup's next "old".
func (sv *server) track(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File  string `json:"file"`
		Start int    `json:"start"`
		End   int    `json:"end"`
		Old   string `json:"old"`
	}
	if !decode(w, r, &req) {
		return
	}
	abs, rel, err := sv.editable(req.File)
	if err != nil {
		jsonError(w, http.StatusForbidden, "source is not an editable project file")
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		jsonError(w, http.StatusNotFound, "cannot read source")
		return
	}
	lines, _ := edit.SplitLines(data)
	if len(lines) == 0 {
		lines = []string{""}
	}
	old := strings.Split(req.Old, "\n")
	if req.Start < 1 || req.End < req.Start || req.End > len(old) {
		jsonError(w, http.StatusBadRequest, "invalid line range")
		return
	}
	b, touched := edit.MapRange(old, lines, edit.LineRange{Start: req.Start, End: req.End})
	writeJSON(w, http.StatusOK, struct {
		reverseResp
		Touched bool   `json:"touched"`
		Gone    bool   `json:"gone"`
		Full    string `json:"full"`
	}{blockResp(rel, lines, b, b.Start), touched, b.End < b.Start, strings.Join(lines, "\n")})
}

func (sv *server) save(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File     string `json:"file"`
		Start    int    `json:"start"`
		End      int    `json:"end"`
		Original string `json:"original"`
		Text     string `json:"text"`
	}
	if !decode(w, r, &req) {
		return
	}
	abs, _, err := sv.editable(req.File)
	if err != nil {
		jsonError(w, http.StatusForbidden, "file is outside the project")
		return
	}
	if req.Start < 1 || req.End < req.Start {
		jsonError(w, http.StatusBadRequest, "invalid line range")
		return
	}
	// A textarea's final newline is not an extra line.
	text := strings.TrimSuffix(strings.TrimSuffix(req.Text, "\n"), "\r")
	err = edit.ReplaceRange(abs, edit.LineRange{Start: req.Start, End: req.End}, req.Original, text)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, edit.ErrConflict):
		jsonError(w, http.StatusConflict, "conflict")
	case errors.Is(err, os.ErrNotExist):
		jsonError(w, http.StatusNotFound, "file not found")
	default:
		// Typically a lock held by an editor, antivirus or OneDrive.
		w.Header().Set("Retry-After", "1")
		jsonError(w, http.StatusServiceUnavailable, "could not write the file (it may be locked); try again: "+err.Error())
	}
}

func (sv *server) engine(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Engine string `json:"engine"`
	}
	if !decode(w, r, &req) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Engine))
	if project.ChooseEngine(name, "", "") != name {
		jsonError(w, http.StatusBadRequest, "unknown engine")
		return
	}
	sv.sess().SetEngine(name)
	w.WriteHeader(http.StatusNoContent)
}

func (sv *server) hint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File string `json:"file"`
	}
	if !decode(w, r, &req) {
		return
	}
	if _, err := sv.sess().Project().Rel(req.File); err != nil {
		jsonError(w, http.StatusForbidden, "file is outside the project")
		return
	}
	sv.sess().Hint(req.File)
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// files lists the project's editable sources, main file first.
func (sv *server) files(w http.ResponseWriter, r *http.Request) {
	p := sv.sess().Project()
	mainRel, _ := p.Rel(p.Main)
	out := []string{mainRel}
	for _, f := range sv.sess().Files() {
		if f != mainRel {
			if _, _, err := sv.editable(f); err == nil {
				out = append(out, f)
			}
		}
	}
	// used: the .tex files the document pulls in (\input, \include, ...), main first.
	writeJSON(w, http.StatusOK, map[string]any{"main": mainRel, "files": out, "used": p.Inputs()})
}

// file returns a whole source file for the source view, as one block that
// /save can replace (lines joined with "\n", like /block).
func (sv *server) file(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File string `json:"file"`
	}
	if !decode(w, r, &req) {
		return
	}
	abs, rel, err := sv.editable(req.File)
	if err != nil {
		jsonError(w, http.StatusForbidden, "source is not an editable project file")
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		jsonError(w, http.StatusNotFound, "cannot read source")
		return
	}
	lines, _ := edit.SplitLines(data)
	if len(lines) == 0 {
		lines = []string{""}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"file":  rel,
		"block": blockJSON{1, len(lines), strings.Join(lines, "\n")},
	})
}

// forward maps file:line to boxes in the shown PDF (source view -> PDF).
func (sv *server) forward(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File string `json:"file"`
		Line int    `json:"line"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Line < 1 {
		jsonError(w, http.StatusBadRequest, "invalid line")
		return
	}
	_, rel, err := sv.editable(req.File)
	if err != nil {
		jsonError(w, http.StatusForbidden, "source is not an editable project file")
		return
	}
	pdf, _ := sv.sess().PDF()
	if pdf == "" {
		jsonError(w, http.StatusServiceUnavailable, "no PDF yet")
		return
	}
	// Blank and markup-only lines have no place of their own: try the
	// nearest lines below, then above.
	var boxes []synctex.Box
	for _, d := range []int{0, 1, 2, 3, 4, 5, -1, -2, -3, -4, -5} {
		n := req.Line + d
		if n < 1 {
			continue
		}
		if bs, err := sv.b.Forward(r.Context(), sv.sess().Project(), pdf, rel, edit.LineRange{Start: n, End: n}); err == nil && len(bs) > 0 {
			boxes = bs
			break
		}
		if r.Context().Err() != nil {
			return
		}
	}
	if len(boxes) == 0 {
		jsonError(w, http.StatusNotFound, "that line has no place in the PDF")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"boxes": boxes})
}

// since reports where the current PDF differs from PDF version req.Version
// (one the viewer showed earlier): the boxes of everything that changed in
// between, whoever changed it. 410 if that version is too old to compare.
func (sv *server) since(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version int `json:"version"`
	}
	if !decode(w, r, &req) {
		return
	}
	changes, v, ok := sv.sess().ChangesSince(r.Context(), req.Version)
	if r.Context().Err() != nil {
		return
	}
	if !ok {
		jsonError(w, http.StatusGone, "that PDF version is no longer kept")
		return
	}
	// pending: the sources are ahead of this PDF (a build is due, running or
	// failed); the viewer asks again once the next PDF is shown.
	writeJSON(w, http.StatusOK, map[string]any{"version": v, "changes": changes, "pending": sv.sess().Pending()})
}

// pickFile shows the open-file dialog (tests replace it).
var pickFile = pick.TexFile

// sess is the session currently served (another main file may replace it).
func (sv *server) sess() *session.Session { return sv.cur.Load() }

// pick shows the system's open-file dialog on the user's desktop (the
// browser cannot give the helper a real path) and switches to the chosen
// main file. Replies {main} or {cancelled: true}.
func (sv *server) pick(w http.ResponseWriter, r *http.Request) {
	if sv.switchTo == nil {
		jsonError(w, http.StatusNotImplemented, "switching files is not available")
		return
	}
	if !sv.swMu.TryLock() {
		jsonError(w, http.StatusConflict, "a file dialog is already open")
		return
	}
	defer sv.swMu.Unlock()
	// Another window's unapplied edits would be lost when every window
	// reloads for the new file: refuse, and flash their Apply buttons.
	if sv.refuseUnapplied(w) {
		return
	}
	cur := sv.sess().Project()
	path, err := pickFile(r.Context(), cur.Root)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not open the file dialog: "+err.Error())
		return
	}
	if path == "" {
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
		return
	}
	if !strings.EqualFold(filepath.Ext(path), ".tex") {
		jsonError(w, http.StatusBadRequest, "not a .tex file: "+path)
		return
	}
	if sv.refuseUnapplied(w) { // edits made while the dialog was open
		return
	}
	if filepath.Clean(path) == filepath.Clean(cur.Main) {
		writeJSON(w, http.StatusOK, map[string]any{"main": cur.Main, "same": true})
		return
	}
	sv.doSwitch(w, path)
}

// refuseUnapplied answers 409 {error, unapplied} and flashes the Apply
// buttons when a page holds unapplied edits.
func (sv *server) refuseUnapplied(w http.ResponseWriter) bool {
	n := sv.pages.status().Unapplied
	if n == 0 {
		return false
	}
	sv.pages.flashDirty()
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":     "another window has unapplied edits: apply or discard them first",
		"unapplied": n,
	})
	return true
}

// doSwitch replaces the session with one for path and answers {main}.
func (sv *server) doSwitch(w http.ResponseWriter, path string) {
	s, err := sv.switchTo(path)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	sv.cur.Store(s)
	sv.gen.Add(1)
	next := make(chan struct{})
	old := sv.genCh.Swap(&next)
	close(*old)
	sv.pages.restartIdle()
	writeJSON(w, http.StatusOK, map[string]any{"main": s.Project().Main})
}

// switchRoute: the mod hands this viewer another main file (reusing an
// automatic viewer nobody is watching instead of starting a new one). It is
// refused while a page holds unapplied edits.
func (sv *server) switchRoute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Main string `json:"main"`
	}
	if !decode(w, r, &req) {
		return
	}
	if sv.switchTo == nil {
		jsonError(w, http.StatusNotImplemented, "switching files is not available")
		return
	}
	if !strings.EqualFold(filepath.Ext(req.Main), ".tex") || !filepath.IsAbs(req.Main) {
		jsonError(w, http.StatusBadRequest, "not an absolute .tex path: "+req.Main)
		return
	}
	if sv.pages.status().Unapplied > 0 {
		jsonError(w, http.StatusConflict, "a viewer window holds unapplied edits")
		return
	}
	if !sv.swMu.TryLock() {
		jsonError(w, http.StatusConflict, "a file dialog is open")
		return
	}
	defer sv.swMu.Unlock()
	sv.doSwitch(w, req.Main)
}

const maxLinks = 20

// newLink mints a one-time link to this viewer, for opening it in another
// browser (each browser needs its own sign-in cookie, and the start link is
// spent by the first one).
func (sv *server) newLink(r *http.Request) string {
	t := randomHex(32)
	sv.mu.Lock()
	if len(sv.links) >= maxLinks { // unused links pile up only if nobody opens them
		sv.links = map[string]bool{}
	}
	sv.links[t] = true
	sv.mu.Unlock()
	return "http://" + r.Host + "/open?t=" + t
}

// link answers {url}: a fresh one-time link (the mod's open tool and /texview
// hand it out, for any browser).
func (sv *server) link(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"url": sv.newLink(r)})
}

// openURL opens a URL in the system's default browser (tests replace it).
var openURL = pick.OpenURL

// browser opens this viewer in the system's default browser (the toolbar's
// "Open in browser" button) and answers {url}.
func (sv *server) browser(w http.ResponseWriter, r *http.Request) {
	url := sv.newLink(r)
	if err := openURL(context.Background(), url); err != nil {
		jsonError(w, http.StatusInternalServerError, "could not open a browser: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": url})
}

// savePath shows the "Save as" dialog (tests replace it).
var savePath = pick.SavePath

// savePDF asks where to save the PDF on screen (the toolbar's Save PDF
// button and Ctrl+S) and writes it there. Replies {path} or {cancelled}.
func (sv *server) savePDF(w http.ResponseWriter, r *http.Request) {
	data, _ := sv.sess().PDFData()
	if data == nil {
		jsonError(w, http.StatusConflict, "no PDF yet: the document has not compiled")
		return
	}
	if !sv.swMu.TryLock() {
		jsonError(w, http.StatusConflict, "a file dialog is already open")
		return
	}
	defer sv.swMu.Unlock()
	p := sv.sess().Project()
	base := filepath.Base(p.Main)
	name := strings.TrimSuffix(base, filepath.Ext(base)) + ".pdf"
	path, err := savePath(r.Context(), p.Root, name)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not open the file dialog: "+err.Error())
		return
	}
	if path == "" {
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
		return
	}
	if !strings.EqualFold(filepath.Ext(path), ".pdf") {
		path += ".pdf"
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		jsonError(w, http.StatusInternalServerError, "could not save the PDF: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path})
}
