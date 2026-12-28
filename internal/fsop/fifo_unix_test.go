//go:build unix

package fsop

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a named pipe blocks until a writer appears, where no cancel can reach
// it, so a copy must refuse one without opening it.
func TestCopyTreeRefusesNamedPipes(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "tree/file.txt", "data", 0o644)
	if err := syscall.Mkfifo(filepath.Join(dir, "tree", "pipe"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- CopyTree(root, "tree", "copy", owner, nil) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("CopyTree reported success for a tree holding a named pipe")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CopyTree blocked on a named pipe")
	}
}
