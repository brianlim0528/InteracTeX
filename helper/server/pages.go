package server

import (
	"net/http"
	"sync"
	"time"
)

// pages tracks the viewer pages connected over /events: how many there are,
// which hold unapplied edits (they say so through /unapplied), and since
// when none has been connected, for the idle exit.
type pages struct {
	mu         sync.Mutex
	m          map[string]*page
	emptySince time.Time     // when the last page left (start time at first)
	idleLimit  time.Duration // 0: never idle out
}

type page struct {
	dirty  bool
	poke   chan struct{} // asks the page to flash its Apply buttons
	others chan int      // latest count of OTHER pages holding unapplied edits
	sent   int           // the count last put on others (pages start at 0)
}

func newPages(limit time.Duration) *pages {
	return &pages{m: map[string]*page{}, emptySince: time.Now(), idleLimit: limit}
}

func (ps *pages) add() (string, *page) {
	id := randomHex(8)
	pg := &page{poke: make(chan struct{}, 1), others: make(chan int, 1)}
	ps.mu.Lock()
	ps.m[id] = pg
	ps.tellLocked()
	ps.mu.Unlock()
	return id, pg
}

func (ps *pages) remove(id string) {
	ps.mu.Lock()
	delete(ps.m, id)
	if len(ps.m) == 0 {
		ps.emptySince = time.Now()
	}
	ps.tellLocked()
	ps.mu.Unlock()
}

func (ps *pages) setDirty(id string, dirty bool) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	pg, ok := ps.m[id]
	if ok && pg.dirty != dirty {
		pg.dirty = dirty
		ps.tellLocked()
	}
	return ok
}

// tellLocked gives every page the number of other pages holding unapplied
// edits (its folder button waits for them). Only the latest count is kept.
func (ps *pages) tellLocked() {
	total := 0
	for _, pg := range ps.m {
		if pg.dirty {
			total++
		}
	}
	for _, pg := range ps.m {
		n := total
		if pg.dirty {
			n--
		}
		if n == pg.sent {
			continue // nothing new for this page
		}
		pg.sent = n
		select {
		case <-pg.others:
		default:
		}
		pg.others <- n
	}
}

// status is what /status answers.
type status struct {
	Pages       int     `json:"pages"`       // viewer pages connected now
	Unapplied   int     `json:"unapplied"`   // of them, how many hold unapplied edits
	IdleSeconds float64 `json:"idleSeconds"` // how long no page has been connected (0 while one is)
	IdleLimit   float64 `json:"idleLimitMinutes"`
	Main        string  `json:"main"`
}

func (ps *pages) status() status {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	st := status{Pages: len(ps.m), IdleLimit: ps.idleLimit.Minutes()}
	for _, pg := range ps.m {
		if pg.dirty {
			st.Unapplied++
		}
	}
	if st.Pages == 0 {
		st.IdleSeconds = time.Since(ps.emptySince).Seconds()
	}
	return st
}

// idledOut reports whether no page has been connected for longer than the
// idle limit.
func (ps *pages) idledOut() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.idleLimit > 0 && len(ps.m) == 0 && time.Since(ps.emptySince) > ps.idleLimit
}

func (ps *pages) setLimit(d time.Duration) {
	ps.mu.Lock()
	ps.idleLimit = d
	ps.mu.Unlock()
}

// flashDirty asks every page with unapplied edits to flash its Apply
// buttons; it answers how many were asked.
func (ps *pages) flashDirty() int {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	n := 0
	for _, pg := range ps.m {
		if pg.dirty {
			select {
			case pg.poke <- struct{}{}:
			default:
			}
			n++
		}
	}
	return n
}

// watchIdle calls onIdle once when the idle limit has passed with no page
// connected (checked every interval).
func (ps *pages) watchIdle(interval time.Duration, onIdle func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		if ps.idledOut() {
			onIdle()
			return
		}
	}
}

// ---- routes ----

// unapplied: a page says whether it holds unapplied edits ({page, dirty}).
func (sv *server) unapplied(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Page  string `json:"page"`
		Dirty bool   `json:"dirty"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !sv.pages.setDirty(req.Page, req.Dirty) {
		jsonError(w, http.StatusNotFound, "no such page")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// statusRoute answers the viewer's state for the mod's list and stop tools.
func (sv *server) statusRoute(w http.ResponseWriter, r *http.Request) {
	st := sv.pages.status()
	st.Main = sv.sess().Project().Main
	writeJSON(w, http.StatusOK, st)
}

// idle sets the idle limit in minutes (0: never close for idleness).
func (sv *server) idle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes float64 `json:"minutes"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Minutes < 0 {
		req.Minutes = 0
	}
	sv.pages.setLimit(time.Duration(req.Minutes * float64(time.Minute)))
	writeJSON(w, http.StatusOK, sv.pages.status())
}

// flashApply makes pages with unapplied edits flash their Apply buttons
// (the mod's stop tool, refused because of them).
func (sv *server) flashApply(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"flashed": sv.pages.flashDirty()})
}

// restartIdle starts the idle clock over (the viewer now shows another
// document), when no page is connected.
func (ps *pages) restartIdle() {
	ps.mu.Lock()
	if len(ps.m) == 0 {
		ps.emptySince = time.Now()
	}
	ps.mu.Unlock()
}
