package trash

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/yundera/files/internal/fsop"
	"github.com/yundera/files/internal/ownership"
)

// slowMoves makes the move of anything named "big" wait, like a copy from another
// disk. started receives once such a move is under way; closing finish ends it.
func slowMoves(s *Store) (started, finish chan struct{}) {
	started, finish = make(chan struct{}, 1), make(chan struct{})
	s.move = func(root *os.Root, src, dest string, o ownership.Owner, prog fsop.Progress) error {
		if path.Base(src) == "big" {
			started <- struct{}{}
			<-finish
		}
		return fsop.Move(root, src, dest, o, prog)
	}
	return started, finish
}

// inTime fails the test when f blocks, which is what a held lock causes.
func inTime(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s blocked behind a slow move", what)
	}
}

func TestSlowPutBlocksNobodyAndIsNotPurged(t *testing.T) {
	s, _, root := newStore(t)
	writeFile(t, root, "Documents/dir/big", "payload")
	writeFile(t, root, "Documents/small", "x")
	if err := os.Symlink("dir", filepath.Join(root, "Documents/alias")); err != nil {
		t.Fatal(err)
	}
	s.cfg.TrashRetention = time.Nanosecond // an entry without metadata expires at once
	started, finish := slowMoves(s)
	var big Item
	result := make(chan error, 1)
	go func() {
		var err error
		big, err = s.Put("/Documents/dir/big", nil)
		result <- err
	}()
	<-started

	inTime(t, "another operation", func() {
		if _, err := s.Put("/Documents/small", nil); err != nil {
			t.Errorf("Put of another file: %v", err)
		}
		for _, p := range []string{"/Documents/dir/big", "/Documents/alias/big", "/Documents/dir"} {
			if _, err := s.Put(p, nil); !errors.Is(err, ErrBusy) {
				t.Errorf("Put(%s) = %v; want ErrBusy", p, err)
			}
		}
		if _, err := s.Purge(); err != nil {
			t.Errorf("Purge: %v", err)
		}
		if err := s.Empty(); err != nil {
			t.Errorf("Empty: %v", err)
		}
		ids, err := s.names()
		if err != nil || len(ids) != 1 {
			t.Errorf("trash holds %v, %v; want only the busy entry", ids, err)
			return
		}
		if err := s.Delete(ids); !errors.Is(err, ErrBusy) {
			t.Errorf("Delete = %v; want ErrBusy", err)
		}
		if _, err := s.Restore(ids[0], fsop.Skip); !errors.Is(err, ErrBusy) {
			t.Errorf("Restore = %v; want ErrBusy", err)
		}
	})

	close(finish)
	if err := <-result; err != nil {
		t.Fatalf("slow Put: %v", err)
	}
	if _, err := s.Restore(big.ID, fsop.Skip); err != nil {
		t.Fatalf("Restore once done: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "Documents/dir/big"))
	if err != nil || string(b) != "payload" {
		t.Errorf("restored = %q, %v", b, err)
	}
}

func TestSlowRestoreBlocksNobodyAndIsNotPurged(t *testing.T) {
	s, _, root := newStore(t)
	writeFile(t, root, "Documents/big", "payload")
	item, err := s.Put("/Documents/big", nil)
	if err != nil {
		t.Fatal(err)
	}
	started, finish := slowMoves(s)
	result := make(chan error, 1)
	go func() {
		_, err := s.Restore(item.ID, fsop.Skip)
		result <- err
	}()
	<-started
	inTime(t, "another operation", func() {
		if err := s.Empty(); err != nil {
			t.Errorf("Empty: %v", err)
		}
		if _, err := s.Restore(item.ID, fsop.Skip); !errors.Is(err, ErrBusy) {
			t.Errorf("second Restore = %v; want ErrBusy", err)
		}
	})
	close(finish)
	if err := <-result; err != nil {
		t.Fatalf("slow Restore: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "Documents/big"))
	if err != nil || string(b) != "payload" {
		t.Errorf("restored = %q, %v", b, err)
	}
}

// The callback given to Put reaches the move, and a cancelled Put leaves no entry
// and no claim.
func TestCancelledPutCanBeRetried(t *testing.T) {
	s, _, root := newStore(t)
	writeFile(t, root, "Documents/note", "x")
	stop := errors.New("stop")
	s.move = func(_ *os.Root, src, _ string, _ ownership.Owner, prog fsop.Progress) error { return prog(1, src) }
	if _, err := s.Put("/Documents/note", func(int64, string) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("Put = %v; want the callback's error", err)
	}
	if ids, err := s.names(); err != nil || len(ids) != 0 {
		t.Errorf("trash holds %v, %v; want nothing", ids, err)
	}
	s.move = fsop.Move
	if _, err := s.Put("/Documents/note", nil); err != nil {
		t.Errorf("Put after a cancel: %v", err)
	}
}

// A finished Restore gives up its claim on the path.
func TestRestoredItemCanBeDeletedAgain(t *testing.T) {
	s, _, root := newStore(t)
	writeFile(t, root, "Documents/note", "x")
	item, err := s.Put("/Documents/note", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(item.ID, fsop.Skip); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put("/Documents/note", nil); err != nil {
		t.Errorf("Put after a restore: %v", err)
	}
}

// So does a failed one, on the entry too.
func TestFailedRestoreCanBeRetried(t *testing.T) {
	s, _, root := newStore(t)
	writeFile(t, root, "Documents/note", "payload")
	item, err := s.Put("/Documents/note", nil)
	if err != nil {
		t.Fatal(err)
	}
	broken := errors.New("broken")
	s.move = func(*os.Root, string, string, ownership.Owner, fsop.Progress) error { return broken }
	if _, err := s.Restore(item.ID, fsop.Skip); !errors.Is(err, broken) {
		t.Fatalf("Restore = %v; want the move's error", err)
	}
	s.move = fsop.Move
	if _, err := s.Restore(item.ID, fsop.Skip); err != nil {
		t.Fatalf("second Restore: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "Documents/note"))
	if err != nil || string(b) != "payload" {
		t.Errorf("restored = %q, %v", b, err)
	}
}
