//go:build unix

package thumb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a named pipe blocks until a writer appears. As many of them as there
// are decode slots must not stop real images from being thumbnailed.
func TestNamedPipesDoNotHoldDecodeSlots(t *testing.T) {
	c, root := newCache(t, 10<<20)
	for _, name := range []string{"a.jpg", "b.jpg"} {
		if err := syscall.Mkfifo(filepath.Join(root, name), 0o644); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := c.GetContext(context.Background(), "/"+name, 256)
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, ErrUnsupported) {
				t.Errorf("GetContext(%s) = %v; want ErrUnsupported", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("GetContext(%s) blocked on a named pipe", name)
		}
	}

	writePNG(t, filepath.Join(root, "ok.png"), 64, 64)
	if err := os.Symlink("ok.png", filepath.Join(root, "link.png")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, p := range []string{"/ok.png", "/link.png"} {
		if _, err := c.GetContext(ctx, p, 256); err != nil {
			t.Errorf("GetContext(%s) = %v; want a thumbnail", p, err)
		}
	}
}
