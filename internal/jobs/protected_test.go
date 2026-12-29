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

// On a merged-usr system /bin is a link, and a rename onto a link replaces it. A
// move with Overwrite must not do that to a protected name.
func TestMoveDoesNotReplaceAProtectedLink(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"usr/bin", "DATA/AppData/filesroot"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("usr/bin", filepath.Join(root, "bin")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "DATA/Documents/bin", "mine")
	cfg := config.Config{DataRoot: root, HostRoot: true, HostDataDir: "/DATA",
		StateDirPath: filepath.Join(root, "DATA/AppData/filesroot"),
		PUID:         -1, PGID: -1, DirMode: 0o755, FileMode: 0o644}
	f, err := vfs.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	r := New(f, cfg, trash.New(f, cfg))

	id, err := r.StartMove([]string{"/DATA/Documents/bin"}, "/", fsop.Overwrite)
	if err != nil {
		t.Fatal(err)
	}
	if st := await(t, r, id); st.Phase != PhaseError {
		t.Errorf("phase = %s; want error", st.Phase)
	}
	if fi, err := os.Lstat(filepath.Join(root, "bin")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("/bin is no longer a link: %v, %v", fi, err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "DATA/Documents/bin")); err != nil || string(b) != "mine" {
		t.Errorf("source = %q, %v; want it untouched", b, err)
	}

	// Keeping both replaces nothing, so it is still allowed.
	id, err = r.StartMove([]string{"/DATA/Documents/bin"}, "/", fsop.KeepBoth)
	if err != nil {
		t.Fatal(err)
	}
	if st := await(t, r, id); st.Phase != PhaseDone {
		t.Errorf("keep both: phase = %s (%s); want done", st.Phase, st.Error)
	}
}
