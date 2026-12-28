package textfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yundera/files/internal/ownership"
)

// Of several saves based on the same version, one wins whole and the others are
// told the file changed.
func TestConcurrentSavesDoNotMix(t *testing.T) {
	f, _, root := newFS(t)
	owner := ownership.Owner{UID: -1, GID: -1, FileMode: 0o644}
	write(t, root, "shared.txt", []byte("v1"))
	base := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(root, "shared.txt"), base, base); err != nil {
		t.Fatal(err)
	}

	contents := make([]string, 8)
	errs := make([]error, len(contents))
	var wg sync.WaitGroup
	for i := range contents {
		contents[i] = strings.Repeat(string(rune('a'+i)), 1000*(i+1))
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = Write(f, owner, "/shared.txt", contents[i], base)
		}()
	}
	wg.Wait()

	winner := -1
	for i, err := range errs {
		switch {
		case err == nil && winner == -1:
			winner = i
		case err == nil:
			t.Errorf("saves %d and %d both succeeded", winner, i)
		case !errors.Is(err, ErrStale):
			t.Errorf("save %d = %v; want ErrStale", i, err)
		}
	}
	if winner == -1 {
		t.Fatal("no save succeeded")
	}
	if b, err := os.ReadFile(filepath.Join(root, "shared.txt")); err != nil || string(b) != contents[winner] {
		t.Errorf("file holds %d bytes, %v; want exactly the winning save", len(b), err)
	}
}

// Saving foo must not touch a file the user happens to have called .foo.tmp.
func TestSaveLeavesAnUnrelatedTmpFileAlone(t *testing.T) {
	f, _, root := newFS(t)
	owner := ownership.Owner{UID: -1, GID: -1, FileMode: 0o644}
	write(t, root, ".foo.tmp", []byte("mine"))
	if _, err := Write(f, owner, "/foo", "new", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(root, ".foo.tmp")); err != nil || string(b) != "mine" {
		t.Errorf(".foo.tmp = %q, %v; want it untouched", b, err)
	}
}
