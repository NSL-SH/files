package fsop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yundera/files/internal/ownership"
)

func symlink(t *testing.T, target, dir, name string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, dir, name, body string, mode os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode() != mode {
		t.Errorf("%s mode = %v; want %v", name, fi.Mode(), mode)
	}
	if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != body {
		t.Errorf("%s = %q, %v; want %q", name, b, err, body)
	}
}

// Whoever owns the destination folder can plant links in it. A copy, or a move
// that falls back to one, must replace the link and leave its target alone.
func TestOverwriteReplacesALinkInsteadOfFollowingIt(t *testing.T) {
	for name, run := range map[string]func(*os.Root) error{
		"copy": func(r *os.Root) error { return CopyTree(r, "backup/app", "app", owner, nil) },
		"move": func(r *os.Root) error { return moveByCopy(r, "backup/app", "app", owner, nil) },
	} {
		for _, target := range []string{"../etc/shadow", "victim", "missing"} {
			t.Run(name+" "+target, func(t *testing.T) {
				root, dir := openRoot(t)
				writeFile(t, dir, "etc/shadow", "root-secret", 0o600)
				writeFile(t, dir, "app/victim", "sibling", 0o600)
				writeFile(t, dir, "backup/app/config", "from-backup", 0o644)
				symlink(t, target, dir, "app/config")

				if err := run(root); err != nil {
					t.Fatal(err)
				}
				wantFile(t, dir, "etc/shadow", "root-secret", 0o600)
				wantFile(t, dir, "app/victim", "sibling", 0o600)
				wantFile(t, dir, "app/config", "from-backup", 0o644)
				if _, err := os.Lstat(filepath.Join(dir, "app/missing")); !os.IsNotExist(err) {
					t.Errorf("the link's missing target was created: %v", err)
				}
			})
		}
	}
}

// A link to a folder is not a folder to merge into.
func TestCopyRefusesToMergeThroughALinkedFolder(t *testing.T) {
	for _, target := range []string{"../etc", "other"} {
		root, dir := openRoot(t)
		writeFile(t, dir, "etc/passwd", "original", 0o644)
		writeFile(t, dir, "app/other/passwd", "original", 0o644)
		writeFile(t, dir, "backup/app/conf/passwd", "from-backup", 0o644)
		symlink(t, target, dir, "app/conf")

		if err := CopyTree(root, "backup/app", "app", owner, nil); err == nil {
			t.Errorf("conf -> %s: CopyTree reported success", target)
		}
		wantFile(t, dir, "etc/passwd", "original", 0o644)
		wantFile(t, dir, "app/other/passwd", "original", 0o644)
	}
}

// The new folder is swapped for a link between its creation and its stamping. The
// link's target must never be stamped, whoever wins.
func TestMkdirAllDoesNotStampTheTargetOfASwappedInLink(t *testing.T) {
	root, dir := openRoot(t)
	for _, d := range []string{"etc", "app/other"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir, d), 0o711); err != nil {
			t.Fatal(err)
		}
	}
	newDir, moved := filepath.Join(dir, "app/new"), filepath.Join(dir, "app/moved")
	o := ownership.Owner{UID: -1, GID: -1, DirMode: 0o775, FileMode: 0o664}

	for i := range 500 {
		target := []string{"../etc", "other"}[i%2]
		done := make(chan struct{})
		go func() {
			defer close(done)
			for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
				if os.Rename(newDir, moved) == nil {
					_ = os.Symlink(target, newDir)
					return
				}
			}
		}()
		_ = MkdirAll(root, "app/new", o) // an error is a refusal, which is fine
		<-done
		for _, d := range []string{"etc", "app/other"} {
			if fi, err := os.Stat(filepath.Join(dir, d)); err != nil || fi.Mode().Perm() != 0o711 {
				t.Fatalf("attempt %d: %s = %v, %v; want mode 0711 untouched", i, d, fi, err)
			}
		}
		_ = os.RemoveAll(newDir)
		_ = os.RemoveAll(moved)
	}
}

// The same check without the race.
func TestOpenDirRefusesALink(t *testing.T) {
	root, dir := openRoot(t)
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, "real", dir, "link")
	if d, err := openDir(root, "link"); err == nil {
		_ = d.Close()
		t.Error("openDir followed a link")
	}
	d, err := openDir(root, "real")
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
}

// The fallback of a move keeps the modes and times of folders and files.
func TestMoveByCopyKeepsModeAndTime(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "src/sub/file", "data", 0o640)
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	if err := os.Chmod(filepath.Join(dir, "src/sub"), 0o710); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"src/sub/file", "src/sub"} {
		if err := os.Chtimes(filepath.Join(dir, p), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := moveByCopy(root, "src", "dst", owner, nil); err != nil {
		t.Fatal(err)
	}
	for p, mode := range map[string]os.FileMode{"dst/sub/file": 0o640, "dst/sub": 0o710} {
		fi, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != mode || !fi.ModTime().Equal(old) {
			t.Errorf("%s = %v %v; want %v %v", p, fi.Mode(), fi.ModTime(), mode, old)
		}
	}
}
