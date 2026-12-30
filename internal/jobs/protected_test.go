package jobs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yundera/files/internal/config"
	"github.com/yundera/files/internal/fsop"
	"github.com/yundera/files/internal/trash"
	"github.com/yundera/files/internal/vfs"
)

// newHostReg lays out a merged-usr server, where /bin is a link.
func newHostReg(t *testing.T) (*Registry, string) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"usr/bin", "srv", "DATA/AppData/filesroot"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("usr/bin", filepath.Join(root, "bin")); err != nil {
		t.Fatal(err)
	}
	return regFor(t, config.Config{DataRoot: root, HostRoot: true, HostDataDir: "/DATA",
		StateDirPath: filepath.Join(root, "DATA/AppData/filesroot"),
		PUID:         -1, PGID: -1, DirMode: 0o755, FileMode: 0o644}), root
}

func regFor(t *testing.T, cfg config.Config) *Registry {
	t.Helper()
	f, err := vfs.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return New(f, cfg, trash.New(f, cfg))
}

// twoDisks returns two folders on different filesystems, and skips the test when
// there is only one.
func twoDisks(t *testing.T) (src, dst string) {
	t.Helper()
	src, err := os.MkdirTemp("/dev/shm", "files-test")
	if err != nil {
		t.Skip("no second filesystem")
	}
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	dst = t.TempDir()
	probe := filepath.Join(src, "probe")
	write(t, src, "probe", "")
	if err := os.Rename(probe, filepath.Join(dst, "probe")); !vfs.IsCrossDevice(err) {
		t.Skip("no second filesystem")
	}
	return src, dst
}

// On a merged-usr system /bin is a link, and a rename onto a link replaces it. A
// move with Overwrite must not do that to a protected name.
func TestMoveDoesNotReplaceAProtectedLink(t *testing.T) {
	r, root := newHostReg(t)
	write(t, root, "DATA/Documents/bin", "mine")
	// Another way to spell "/".
	if err := os.Symlink("..", filepath.Join(root, "DATA/up")); err != nil {
		t.Fatal(err)
	}

	for _, dest := range []string{"/", "/DATA/up"} {
		id, err := r.StartMove([]string{"/DATA/Documents/bin"}, dest, fsop.Overwrite)
		if err != nil {
			t.Fatal(err)
		}
		if st := await(t, r, id); st.Phase != PhaseError {
			t.Errorf("to %s: phase = %s; want error", dest, st.Phase)
		}
		if fi, err := os.Lstat(filepath.Join(root, "bin")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("to %s: /bin is no longer a link: %v, %v", dest, fi, err)
		}
		if b, err := os.ReadFile(filepath.Join(root, "DATA/Documents/bin")); err != nil || string(b) != "mine" {
			t.Fatalf("to %s: source = %q, %v; want it untouched", dest, b, err)
		}
	}

	// Keeping both replaces nothing, so it is still allowed.
	id, err := r.StartMove([]string{"/DATA/Documents/bin"}, "/", fsop.KeepBoth)
	if err != nil {
		t.Fatal(err)
	}
	if st := await(t, r, id); st.Phase != PhaseDone {
		t.Errorf("keep both: phase = %s (%s); want done", st.Phase, st.Error)
	}
}

// A rename replaces an empty folder, owner and mode included.
func TestMoveDoesNotReplaceAnEmptyProtectedFolder(t *testing.T) {
	r, root := newHostReg(t)
	write(t, root, "DATA/Documents/srv/a", "mine")
	id, err := r.StartMove([]string{"/DATA/Documents/srv"}, "/", fsop.Overwrite)
	if err != nil {
		t.Fatal(err)
	}
	if st := await(t, r, id); st.Phase != PhaseError {
		t.Errorf("phase = %s; want error", st.Phase)
	}
	if _, err := os.Stat(filepath.Join(root, "DATA/Documents/srv/a")); err != nil {
		t.Errorf("the source was moved: %v", err)
	}
}

// From another disk a move merges into the folder that is there. That replaces
// nothing, so a protected folder accepts it.
func TestMoveFromAnotherDiskMergesIntoAProtectedFolder(t *testing.T) {
	src, dst := twoDisks(t)
	write(t, src, "AppData/new", "new")
	write(t, dst, "AppData/old", "old")

	// AppData is protected because it holds the state folder.
	r := regFor(t, config.Config{DataRoot: "/", StateDirPath: filepath.Join(dst, "AppData/files"),
		PUID: -1, PGID: -1, DirMode: 0o755, FileMode: 0o644})
	id, err := r.StartMove([]string{src + "/AppData"}, dst, fsop.Overwrite)
	if err != nil {
		t.Fatal(err)
	}
	if st := await(t, r, id); st.Phase != PhaseDone {
		t.Fatalf("phase = %s (%s); want done", st.Phase, st.Error)
	}
	for _, name := range []string{"old", "new"} {
		if b, err := os.ReadFile(filepath.Join(dst, "AppData", name)); err != nil || string(b) != name {
			t.Errorf("%s = %q, %v", name, b, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(src, "AppData")); !os.IsNotExist(err) {
		t.Errorf("the source is still there: %v", err)
	}
}
