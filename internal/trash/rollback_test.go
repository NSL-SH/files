package trash

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A delete whose metadata cannot be written must leave the file where it was.
func TestPutRollsBackWhenMetadataCannotBeWritten(t *testing.T) {
	s, _, root := newStore(t)
	writeFile(t, root, "Documents/note.txt", "hello")
	// os.Root refuses to create a file with bits outside 0o777, so writeMeta
	// fails while the moves still work.
	s.owner.FileMode = 0o1644

	if _, err := s.Put("/Documents/note.txt", nil); err == nil {
		t.Fatal("Put succeeded without recording metadata")
	}
	b, err := os.ReadFile(filepath.Join(root, "Documents", "note.txt"))
	if err != nil || string(b) != "hello" {
		t.Errorf("after rollback content = %q, %v; want %q", b, err, "hello")
	}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(s.rel())))
	if err != nil || len(entries) != 0 {
		t.Errorf("trash holds %d entries, %v; want 0", len(entries), err)
	}
}

// When the payload cannot be moved back, the trash holds the only copy: it must
// survive, and the error must say where it is.
func TestFailedRollbackKeepsThePayload(t *testing.T) {
	s, _, root := newStore(t)
	item := Item{ID: "entry", Name: "note.txt", OriginalPath: "/Gone/note.txt"}
	payload := s.rel(item.ID, "payload", item.Name)
	writeFile(t, root, payload, "hello")

	// The parent directory does not exist, so the move back fails.
	err := s.rollback(item, "Gone/note.txt")
	if err == nil {
		t.Fatal("rollback into a missing directory succeeded")
	}
	if !strings.Contains(err.Error(), payload) {
		t.Errorf("error %q does not name the payload location %q", err, payload)
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(payload)))
	if err != nil || string(b) != "hello" {
		t.Errorf("payload = %q, %v; want %q", b, err, "hello")
	}
}
