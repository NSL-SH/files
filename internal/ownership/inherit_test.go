package ownership

import (
	"os"
	"path/filepath"
	"testing"
)

// What is created in a folder takes that folder's owner and mode, except the
// "other" write bit: a file made in /tmp must not be writable by everyone.
func TestInTakesTheParentsOwnerAndMode(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Ids no test user has, so that keeping them shows.
	o := Owner{UID: 54321, GID: 54322, DirMode: 0o700, FileMode: 0o600, Inherit: true}
	for _, c := range []struct {
		parent            string
		mode              os.FileMode
		wantDir, wantFile os.FileMode
	}{
		{"app", 0o770, 0o770, 0o660},
		{"tmp", 0o777 | os.ModeSticky, 0o775, 0o664},
	} {
		p := filepath.Join(dir, c.parent)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, c.mode); err != nil {
			t.Fatal(err)
		}
		uid, gid, _ := statOf(t, p)

		at := o.In(root, c.parent+"/new")
		if at.DirMode != c.wantDir || at.FileMode != c.wantFile {
			t.Errorf("in %s (%v): folder %v, file %v; want %v, %v", c.parent, c.mode, at.DirMode, at.FileMode, c.wantDir, c.wantFile)
		}
		if at.UID != uid || at.GID != gid {
			t.Errorf("in %s: owner %d:%d; want the parent's %d:%d", c.parent, at.UID, at.GID, uid, gid)
		}
	}
}
