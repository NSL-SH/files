package trash

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An entry whose metadata is missing or corrupt is invisible to List, so Purge
// has to find it on its own or it holds its disk space forever. A recent one is
// kept: it gets the same retention as everything else.
func TestPurgeClearsExpiredEntriesWithoutReadableMetadata(t *testing.T) {
	s, _, root := newStore(t)
	trashDir := filepath.Join("AppData", "files", "trash")
	missing := "20200101T000000Z-00000001"
	corrupt := "20200101T000000Z-00000002"
	undated := "undated" // no timestamp in the id: aged by the directory's mtime
	recent := newID(time.Now())
	for _, id := range []string{missing, corrupt, undated, recent} {
		writeFile(t, root, filepath.Join(trashDir, id, "payload", "f.txt"), "x")
	}
	writeFile(t, root, filepath.Join(trashDir, corrupt, "meta.json"), "{not json")
	old := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, trashDir, undated), old, old); err != nil {
		t.Fatal(err)
	}

	n, err := s.Purge()
	if err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if n != 3 {
		t.Errorf("purged %d entries; want 3", n)
	}
	for _, id := range []string{missing, corrupt, undated} {
		if _, err := os.Stat(filepath.Join(root, trashDir, id)); !os.IsNotExist(err) {
			t.Errorf("expired entry %s is still on disk (err = %v)", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, trashDir, recent, "payload", "f.txt")); err != nil {
		t.Errorf("a recent entry was purged before its retention: %v", err)
	}
}

// Zero retention disables purging by age, for these entries too.
func TestPurgeKeepsUnreadableEntriesWhenRetentionIsDisabled(t *testing.T) {
	s, _, root := newStore(t)
	s.cfg.TrashRetention = 0
	rel := filepath.Join("AppData", "files", "trash", "20200101T000000Z-00000001", "payload", "f.txt")
	writeFile(t, root, rel, "x")
	if n, err := s.Purge(); err != nil || n != 0 {
		t.Errorf("Purge = %d, %v; want 0, nil", n, err)
	}
	if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
		t.Errorf("entry purged with retention disabled: %v", err)
	}
}
