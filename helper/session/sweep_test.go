package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSweepStale(t *testing.T) {
	tmp := t.TempDir()
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(tmp, name)
		os.MkdirAll(filepath.Join(p, "v1"), 0o700)
		if age > 0 {
			old := time.Now().Add(-age)
			os.Chtimes(p, old, old)
		}
		return p
	}
	// A process that has finished: its id is free.
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	dead := mk(fmt.Sprintf("interactex-%d-123", cmd.Process.Pid), 0)
	mine := mk(fmt.Sprintf("interactex-%d-456", os.Getpid()), 0)
	oldStyle := mk("texview-789", 48*time.Hour)
	recentOld := mk("texview-790", time.Minute)
	other := mk("something-else", 48*time.Hour)

	sweepStale(tmp)
	for p, want := range map[string]bool{dead: false, mine: true, oldStyle: false, recentOld: true, other: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s: exists=%v, want %v", filepath.Base(p), err == nil, want)
		}
	}
}
