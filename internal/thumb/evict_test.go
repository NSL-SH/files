package thumb

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"testing"
)

const entrySize = 100

// storeN stores n entries of entrySize bytes and returns how many of those
// stores rescanned the directory. Without a scan the running total grows by
// exactly the stored size; a scan over the cap evicts, so it never does.
func storeN(c *Cache, prefix string, n int) (scans int) {
	for i := 0; i < n; i++ {
		before := c.total
		c.store(path.Join(c.dirRel(), fmt.Sprintf("%s%04d.jpg", prefix, i)), make([]byte, entrySize))
		if c.total != before+entrySize {
			scans++
		}
	}
	return scans
}

func cacheSize(t *testing.T, root string) (total int64) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "AppData", "files", "thumbs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += fi.Size()
	}
	return total
}

// Once the cache is full, one scan must make room for many stores. Evicting only
// to just under the cap would rescan the whole directory on every store.
func TestFullCacheDoesNotRescanOnEveryStore(t *testing.T) {
	const limit = 100 * entrySize
	c, root := newCache(t, limit)

	storeN(c, "fill", 100)
	if got := cacheSize(t, root); got != limit {
		t.Fatalf("cache holds %d bytes after filling; want exactly the cap, %d", got, limit)
	}

	// Each scan frees about 10 entries, so 50 stores need about 5.
	scans := storeN(c, "more", 50)
	if scans == 0 || scans > 6 {
		t.Errorf("50 stores on a full cache scanned the directory %d times; want 1 to 6", scans)
	}
	got := cacheSize(t, root)
	if got > limit {
		t.Errorf("cache holds %d bytes; want at most %d", got, limit)
	}
	if got != c.total {
		t.Errorf("running total = %d; the directory holds %d", c.total, got)
	}
}

// What an earlier process left on disk counts towards the cap.
func TestCacheCountsEntriesFromAnEarlierProcess(t *testing.T) {
	const limit = 100 * entrySize
	c, root := newCache(t, limit)
	storeN(c, "old", 100)

	restarted := New(c.fs, c.cfg)
	storeN(restarted, "new", 1)
	if got := cacheSize(t, root); got > limit {
		t.Errorf("cache holds %d bytes after a restart; want at most %d", got, limit)
	}
}
