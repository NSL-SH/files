package fsop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yundera/files/internal/ownership"
)

// The part of TestMoveAcrossFilesystemsKeepsOwnerModeAndTime that needs neither
// root nor a second filesystem, so that it also runs in CI.
func TestMoveByCopyKeepsSpecialBitsAndPrivateModes(t *testing.T) {
	root, dir := openRoot(t)
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	want := map[string]os.FileMode{
		"d/shadow": 0o640,
		"d/key":    0o600,
		"d/su":     0o755 | os.ModeSetuid,
		"d":        0o710 | os.ModeDir,
	}
	for _, name := range []string{"d/shadow", "d/key", "d/su", "d"} { // the folder last: filling it changes its time
		p := filepath.Join(dir, name)
		if name != "d" {
			writeFile(t, dir, name, "secret", 0o600)
		}
		if err := os.Chmod(p, want[name]); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}

	o := ownership.Owner{UID: -1, GID: -1, DirMode: 0o775, FileMode: 0o664}
	if err := moveByCopy(root, "d", "moved", o, nil); err != nil {
		t.Fatal(err)
	}
	for name, mode := range want {
		fi, _ := stat(t, filepath.Join(dir, "moved", name[1:]))
		if fi.Mode() != mode || !fi.ModTime().Equal(old) {
			t.Errorf("%s = %v %v; want %v %v", name, fi.Mode(), fi.ModTime(), mode, old)
		}
	}
}

// A copy on a whole server keeps each file's own mode, whatever the folder it
// lands in: a script stays executable and a private key stays private.
func TestInheritingCopyKeepsEachMode(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "src/run.sh", "#!", 0o755)
	writeFile(t, dir, "src/key", "k", 0o600)
	if err := os.Chmod(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dir, "app")
	if err := os.Mkdir(app, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(app, 0o770); err != nil {
		t.Fatal(err)
	}

	o := ownership.Owner{UID: -1, GID: -1, DirMode: 0o700, FileMode: 0o640, Inherit: true}
	if err := CopyTree(root, "src", "app/src", o, nil); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"src": 0o755, "src/run.sh": 0o755, "src/key": 0o600} {
		if fi, _ := stat(t, filepath.Join(app, name)); fi.Mode().Perm() != mode {
			t.Errorf("%s mode = %v; want %v", name, fi.Mode().Perm(), mode)
		}
	}
}
