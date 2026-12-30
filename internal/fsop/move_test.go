package fsop

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Callers clean up the destination of a failed move, so they must be able to
// tell "the copy failed" from "the copy is complete and the source may not be".
func TestMoveByCopyTellsWhichHalfFailed(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "tree/file.txt", "data", 0o644)

	// RemoveAll refuses a path ending in a dot, after the copy has succeeded.
	if err := moveByCopy(root, "tree/.", "copy", owner, nil); !errors.Is(err, ErrSourceNotRemoved) {
		t.Errorf("failed source removal = %v; want ErrSourceNotRemoved", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "copy", "file.txt")); err != nil || string(b) != "data" {
		t.Errorf("copy = %q, %v; want it complete", b, err)
	}

	if err := moveByCopy(root, "tree", "missing/copy", owner, nil); err == nil || errors.Is(err, ErrSourceNotRemoved) {
		t.Errorf("failed copy = %v; want an error other than ErrSourceNotRemoved", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tree", "file.txt")); err != nil {
		t.Errorf("source after a failed copy: %v; want it intact", err)
	}
}
