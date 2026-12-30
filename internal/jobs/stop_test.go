package jobs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yundera/files/internal/config"
	"github.com/yundera/files/internal/fsop"
)

// This is how a cancel reaches a move or a delete that copies between disks.
func TestStopOnReportsTheCancel(t *testing.T) {
	cancel := make(chan struct{})
	prog := stopOn(cancel)
	if err := prog(1, "f"); err != nil {
		t.Errorf("before the cancel: %v", err)
	}
	close(cancel)
	if err := prog(2, "f"); !errors.Is(err, ErrCancelled) {
		t.Errorf("after the cancel: %v; want ErrCancelled", err)
	}
}

// A cancel must stop the copy of the item a move or a delete is on, not only the
// items after it.
func TestCancelStopsACopyFromAnotherDisk(t *testing.T) {
	// Sparse, so it takes no room on the source disk, but long to copy.
	const size = 1 << 30

	for name, c := range map[string]struct {
		start func(r *Registry, src, dst string) (string, error)
		// partial matches the unfinished copy, left what must be gone afterwards.
		partial, left string
	}{
		"move": {
			start: func(r *Registry, src, dst string) (string, error) {
				return r.StartMove([]string{src}, dst, fsop.Skip)
			},
			partial: "big",
			left:    "big",
		},
		"delete": {
			start: func(r *Registry, src, _ string) (string, error) {
				return r.StartDelete([]string{src})
			},
			partial: "state/trash/*/payload/big",
			left:    "state/trash/*",
		},
	} {
		t.Run(name, func(t *testing.T) {
			srcDir, dst := twoDisks(t)
			write(t, srcDir, "big", "")
			src := filepath.Join(srcDir, "big")
			if err := os.Truncate(src, size); err != nil {
				t.Fatal(err)
			}
			r := regFor(t, config.Config{DataRoot: "/", StateDirPath: filepath.Join(dst, "state"),
				PUID: -1, PGID: -1, DirMode: 0o755, FileMode: 0o644})

			id, err := c.start(r, src, dst)
			if err != nil {
				t.Fatal(err)
			}
			// An earlier cancel would be caught before the copy starts.
			awaitMatch(t, filepath.Join(dst, c.partial))
			if err := r.Cancel(id); err != nil {
				t.Fatalf("Cancel: %v", err)
			}

			if st := await(t, r, id); st.Phase != PhaseCancelled {
				t.Errorf("phase = %s (%s); want cancelled", st.Phase, st.Error)
			}
			if fi, err := os.Stat(src); err != nil {
				t.Errorf("source: %v; want it intact", err)
			} else if fi.Size() != size {
				t.Errorf("source size = %d; want %d", fi.Size(), size)
			}
			if left, err := filepath.Glob(filepath.Join(dst, c.left)); err != nil || len(left) != 0 {
				t.Errorf("left behind: %v, %v; want nothing", left, err)
			}
		})
	}
}

// awaitMatch waits for a file matching pattern to appear.
func awaitMatch(t *testing.T, pattern string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if found, err := filepath.Glob(pattern); err != nil {
			t.Fatal(err)
		} else if len(found) > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%s did not appear in time", pattern)
}
