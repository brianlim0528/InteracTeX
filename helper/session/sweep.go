package session

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// oldNameAge is how old a folder from before the rename (texview-*, no
// process id in its name) must be before it is taken for abandoned.
const oldNameAge = 24 * time.Hour

// sweepStale deletes the folders of helpers that are gone: each keeps its
// PDF copies in <tmp>/interactex-<pid>-*, removed when it exits normally,
// but left behind when it is killed (or the computer stops). A folder whose
// process no longer runs is removed; so is an old-style texview-* folder
// untouched for a day.
func sweepStale(tmp string) {
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(tmp, name)
		switch {
		case strings.HasPrefix(name, "interactex-"):
			pidText, _, _ := strings.Cut(strings.TrimPrefix(name, "interactex-"), "-")
			pid, err := strconv.Atoi(pidText)
			if err != nil || pid == os.Getpid() || processAlive(pid) {
				continue
			}
			os.RemoveAll(path)
		case strings.HasPrefix(name, "texview-"):
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > oldNameAge {
				os.RemoveAll(path)
			}
		}
	}
}
