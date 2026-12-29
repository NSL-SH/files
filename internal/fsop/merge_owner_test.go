package fsop

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yundera/files/internal/ownership"
)

// What a copy adds to a folder that was already there belongs to that folder's
// owner, at every level, and not to the owner of the folder above it.
func TestInheritMergeTakesTheExistingFoldersOwner(t *testing.T) {
	needRoot(t)
	root, dir := openRoot(t)
	for _, f := range []string{"a", "z", "sub/new", "made/new"} {
		writeFile(t, dir, "src/"+f, "x", 0o600)
	}
	if err := os.Symlink("a", filepath.Join(dir, "src/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "dst/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(filepath.Join(dir, "dst"), 70, 71); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(filepath.Join(dir, "dst/sub"), 80, 81); err != nil {
		t.Fatal(err)
	}

	if err := CopyTree(root, "src", "dst", ownership.Owner{Inherit: true}, nil); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][2]uint32{
		"dst": {70, 71}, "dst/a": {70, 71}, "dst/z": {70, 71}, "dst/link": {70, 71},
		"dst/made": {70, 71}, "dst/made/new": {70, 71},
		"dst/sub": {80, 81}, "dst/sub/new": {80, 81},
	} {
		if _, st := stat(t, filepath.Join(dir, name)); st.Uid != want[0] || st.Gid != want[1] {
			t.Errorf("%s = %d:%d; want %d:%d", name, st.Uid, st.Gid, want[0], want[1])
		}
	}
}

// The same without root: the temp folder belongs to someone else, so stamping its
// owner on a file fails and is logged, while stamping our own succeeds.
func TestInheritMergeDoesNotUseTheOwnerAboveTheExistingFolder(t *testing.T) {
	tmp := os.TempDir()
	fi, err := os.Stat(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 || ownership.Capture(fi).UID == os.Getuid() {
		t.Skip("needs a temp folder owned by another user, and no root")
	}
	var dirs [2]string
	for i := range dirs {
		if dirs[i], err = os.MkdirTemp(tmp, "files-test"); err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dirs[i])
	}
	writeFile(t, dirs[0], "new.conf", "x", 0o600)
	root, err := os.OpenRoot(tmp)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	var logged bytes.Buffer
	out := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(out)
	if err := CopyTree(root, filepath.Base(dirs[0]), filepath.Base(dirs[1]), ownership.Owner{Inherit: true}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dirs[1], "new.conf")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logged.String(), "cannot chown") {
		t.Errorf("the new file was given the owner of the folder above: %s", logged.String())
	}
}
