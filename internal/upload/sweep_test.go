package upload

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The .info sidecar is written once, at creation, so its age says nothing about
// an upload that is still receiving chunks. The data file decides for both.
func TestSweepJudgesAnUploadByItsDataFile(t *testing.T) {
	m, _ := newManager(t)
	old := time.Now().Add(-2 * abandonedAfter)
	put := func(name string, aged bool) {
		p := filepath.Join(m.cfg.UploadDir(), name)
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if aged {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Data before sidecar: New runs a sweep of its own in the background.
	put("active", false)
	put("active.info", true)
	put("abandoned", true)
	put("abandoned.info", true)
	put("orphan-old.info", true)
	put("orphan-new.info", false)

	m.sweepAbandoned()

	for name, want := range map[string]bool{
		"active": true, "active.info": true,
		"abandoned": false, "abandoned.info": false,
		"orphan-old.info": false, "orphan-new.info": true,
	} {
		_, err := os.Stat(filepath.Join(m.cfg.UploadDir(), name))
		if got := err == nil; got != want {
			t.Errorf("%s kept = %v; want %v", name, got, want)
		}
	}
}
