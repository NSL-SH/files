package trash

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yundera/files/internal/fsop"
)

// When the original could only be partly removed, the trash holds the only
// complete copy: it must stay, and be restorable like any other item.
func TestKeepCopyLeavesARestorableItem(t *testing.T) {
	s, _, root := newStore(t)
	item := Item{ID: "entry", Name: "note.txt", OriginalPath: "/Documents/note.txt"}
	writeFile(t, root, s.rel(item.ID, "payload", item.Name), "hello")

	if err := s.keepCopy(item, fsop.ErrSourceNotRemoved); !errors.Is(err, fsop.ErrSourceNotRemoved) {
		t.Errorf("keepCopy = %v; want it to still report the failure", err)
	}
	items, err := s.List()
	if err != nil || len(items) != 1 {
		t.Fatalf("List = %v, %v; want the kept item", items, err)
	}
	if _, err := s.Restore(item.ID, fsop.Skip); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "Documents", "note.txt"))
	if err != nil || string(b) != "hello" {
		t.Errorf("restored = %q, %v; want %q", b, err, "hello")
	}
}
