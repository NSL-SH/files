package vfs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/yundera/files/internal/config"
)

// newHost lays out a tree like a server's "/", bind-mounted at a temp dir.
func newHost(t *testing.T) (*FS, string) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"etc/alternatives", "usr/bin", "run", "proc/1", "dev", "DATA/Documents", "DATA/AppData/filesroot"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "usr/bin/vim"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := New(config.Config{DataRoot: root, HostRoot: true, HostDataDir: "/DATA", StateDirPath: filepath.Join(root, "DATA/AppData/filesroot")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f, root
}

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func TestResolveFollowsHostLinks(t *testing.T) {
	f, root := newHost(t)
	link(t, "usr/bin", filepath.Join(root, "bin"))
	link(t, "/usr/bin/vim", filepath.Join(root, "etc/alternatives/vi"))
	link(t, "/etc/alternatives/vi", filepath.Join(root, "usr/bin/vi"))
	link(t, "../../../../etc", filepath.Join(root, "usr/up"))
	link(t, "/loop", filepath.Join(root, "loop"))
	link(t, "/proc/1", filepath.Join(root, "etc/kernel"))
	link(t, "/DATA/AppData/filesroot", filepath.Join(root, "etc/state"))

	for in, want := range map[string]string{
		"bin/vi":      "usr/bin/vim",
		"usr/up":      "etc", // ".." above "/" is "/", as on the host
		"etc/new.cfg": "etc/new.cfg",
		".":           ".",
	} {
		if got, err := f.Resolve(in); err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := f.Resolve("loop"); err == nil {
		t.Error("Resolve(loop) succeeded")
	}
	for _, in := range []string{"etc/kernel", "etc/state"} {
		if _, err := f.Resolve(in); !errors.Is(err, ErrHidden) {
			t.Errorf("Resolve(%q) error = %v; want ErrHidden", in, err)
		}
	}
	h, err := f.Open("/bin/vi")
	if err != nil {
		t.Fatalf("Open through absolute links: %v", err)
	}
	_ = h.Close()
	if !f.LinksToDir("bin") || f.LinksToDir("usr/bin/vi") {
		t.Error("LinksToDir tells folders and files apart wrongly")
	}
}

// Outside HostRoot mode an absolute link may point into the data folder, and
// nowhere else.
func TestResolveKeepsADataFolderConfined(t *testing.T) {
	f, root := newFS(t)
	link(t, filepath.Join(root, "Documents"), filepath.Join(root, "Downloads/docs"))
	link(t, "/etc", filepath.Join(root, "Downloads/etc"))
	link(t, "../../../etc", filepath.Join(root, "Downloads/up"))
	link(t, root+"-other", filepath.Join(root, "Downloads/sibling"))

	if got, err := f.Resolve("Downloads/docs/note.txt"); err != nil || got != "Documents/note.txt" {
		t.Errorf("Resolve(inside link) = %q, %v", got, err)
	}
	for _, in := range []string{"Downloads/etc", "Downloads/etc/passwd", "Downloads/up", "Downloads/sibling"} {
		if got, err := f.Resolve(in); err == nil {
			t.Errorf("Resolve(%q) = %q; want a refusal", in, got)
		}
	}
}

func TestHostRootHidesAndProtects(t *testing.T) {
	f, _ := newHost(t)
	for _, p := range []string{"/proc", "/proc/1/mem", "/dev/sda", "/sys", "/DATA/AppData/filesroot/trash"} {
		if _, err := f.Clean(p); !errors.Is(err, ErrHidden) {
			t.Errorf("Clean(%q) error = %v; want ErrHidden", p, err)
		}
	}
	for _, rel := range []string{"etc", "usr", "DATA", "DATA/AppData"} {
		if f.Protected(rel) == nil {
			t.Errorf("Protected(%q) = nil", rel)
		}
	}
	for _, rel := range []string{"etc/nginx", "DATA/Documents", "swapfile", "DATA/AppData/files"} {
		if err := f.Protected(rel); err != nil {
			t.Errorf("Protected(%q) = %v", rel, err)
		}
	}
}

// Opening a pipe with no writer blocks for ever unless the open is non-blocking.
func TestOpenRefusesAPipe(t *testing.T) {
	f, root := newHost(t)
	if err := syscall.Mkfifo(filepath.Join(root, "run/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Open("/run/pipe"); !errors.Is(err, ErrNotRegular) {
		t.Errorf("Open(pipe) error = %v; want ErrNotRegular", err)
	}
}
