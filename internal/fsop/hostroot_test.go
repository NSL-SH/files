package fsop

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/yundera/files/internal/ownership"
	"github.com/yundera/files/internal/vfs"
)

func stat(t *testing.T, p string) (os.FileInfo, *syscall.Stat_t) {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi, fi.Sys().(*syscall.Stat_t)
}

func needRoot(t *testing.T) {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("needs root to chown")
	}
}

// A move to another filesystem must leave what a rename would have: a trashed
// /etc/shadow keeps its owner and stays unreadable to others.
func TestMoveAcrossFilesystemsKeepsOwnerModeAndTime(t *testing.T) {
	needRoot(t)
	src, err := os.MkdirTemp("/dev/shm", "files-test")
	if err != nil {
		t.Skip("no second filesystem")
	}
	defer os.RemoveAll(src)
	dst := t.TempDir()
	if _, a := stat(t, src); true {
		if _, b := stat(t, dst); a.Dev == b.Dev {
			t.Skip("no second filesystem")
		}
	}
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	writeFile(t, src, "d/shadow", "secret", 0o640)
	writeFile(t, src, "d/su", "bin", 0o755)
	os.Chown(filepath.Join(src, "d/shadow"), 12, 34)
	os.Chmod(filepath.Join(src, "d/su"), 0o755|os.ModeSetuid)
	os.Symlink("/etc/nowhere", filepath.Join(src, "d/link"))
	os.Lchown(filepath.Join(src, "d/link"), 12, 34)
	os.Chmod(filepath.Join(src, "d"), 0o710)
	os.Chtimes(filepath.Join(src, "d/shadow"), old, old)
	os.Chtimes(filepath.Join(src, "d"), old, old)

	root, err := os.OpenRoot("/")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	o := ownership.Owner{UID: 1000, GID: 1000, DirMode: 0o775, FileMode: 0o664}
	if err := Move(root, src[1:]+"/d", dst[1:]+"/d", o, nil); err != nil {
		t.Fatal(err)
	}
	fi, st := stat(t, filepath.Join(dst, "d/shadow"))
	if st.Uid != 12 || st.Gid != 34 || fi.Mode().Perm() != 0o640 || !fi.ModTime().Equal(old) {
		t.Errorf("shadow = %d:%d %v %v", st.Uid, st.Gid, fi.Mode(), fi.ModTime())
	}
	if fi, _ := stat(t, filepath.Join(dst, "d/su")); fi.Mode()&os.ModeSetuid == 0 {
		t.Errorf("su lost setuid: %v", fi.Mode())
	}
	if _, st := stat(t, filepath.Join(dst, "d/link")); st.Uid != 12 {
		t.Errorf("link owner = %d", st.Uid)
	}
	if fi, _ := stat(t, filepath.Join(dst, "d")); fi.Mode().Perm() != 0o710 || !fi.ModTime().Equal(old) {
		t.Errorf("folder = %v %v", fi.Mode(), fi.ModTime())
	}
	if _, err := os.Lstat(filepath.Join(src, "d")); !os.IsNotExist(err) {
		t.Error("the source is still there")
	}
}

func TestInheritTakesTheParentsOwner(t *testing.T) {
	needRoot(t)
	root, dir := openRoot(t)
	os.MkdirAll(filepath.Join(dir, "app"), 0o755)
	os.Chmod(filepath.Join(dir, "app"), 0o770)
	os.Chown(filepath.Join(dir, "app"), 70, 71)
	writeFile(t, dir, "src/run.sh", "#!", 0o755)
	writeFile(t, dir, "src/key", "k", 0o600)
	o := ownership.Owner{DirMode: 0o700, FileMode: 0o600, Inherit: true}

	if err := CopyTree(root, "src", "app/src", o, nil); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"app/src": 0o755, "app/src/run.sh": 0o755, "app/src/key": 0o600} {
		if fi, st := stat(t, filepath.Join(dir, name)); st.Uid != 70 || st.Gid != 71 || fi.Mode().Perm() != mode {
			t.Errorf("%s = %d:%d %v; want 70:71 %v", name, st.Uid, st.Gid, fi.Mode(), mode)
		}
	}
	if err := MkdirAll(root, "app/a/b", o); err != nil {
		t.Fatal(err)
	}
	if fi, st := stat(t, filepath.Join(dir, "app/a/b")); st.Uid != 70 || fi.Mode().Perm() != 0o770 {
		t.Errorf("app/a/b = %d %v", st.Uid, fi.Mode())
	}

	// A sticky world-writable parent must not make world-writable files.
	os.Mkdir(filepath.Join(dir, "tmp"), 0o755)
	os.Chmod(filepath.Join(dir, "tmp"), 0o777|os.ModeSticky)
	if at := o.In(root, "tmp/x"); at.FileMode != 0o664 || at.DirMode != 0o775 {
		t.Errorf("in /tmp: file %v, folder %v", at.FileMode, at.DirMode)
	}
}

// Merging into a folder that exists must not change its mode or owner.
func TestCopyLeavesAnExistingFolderAlone(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "src/a", "new", 0o644)
	writeFile(t, dir, "dst/b", "old", 0o644)
	os.Chmod(filepath.Join(dir, "dst"), 0o711)
	if err := CopyTree(root, "src", "dst", owner, nil); err != nil {
		t.Fatal(err)
	}
	if fi, _ := stat(t, filepath.Join(dir, "dst")); fi.Mode().Perm() != 0o711 {
		t.Errorf("dst mode = %v; want 0711", fi.Mode())
	}
}

func TestCopyRefusesAPipe(t *testing.T) {
	root, dir := openRoot(t)
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyTree(root, "pipe", "copy", owner, nil); !errors.Is(err, vfs.ErrNotRegular) {
		t.Errorf("CopyTree(pipe) error = %v; want ErrNotRegular", err)
	}
}
