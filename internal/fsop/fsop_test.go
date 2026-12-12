package fsop

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yundera/files/internal/ownership"
)

var owner = ownership.Owner{UID: -1, GID: -1, DirMode: 0o755, FileMode: 0o644}

func openRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, dir
}

func writeFile(t *testing.T, dir, name, body string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// Each policy decides what happens to an existing destination. An unknown or
// missing policy (the JSON conflict field is optional) must refuse rather than
// fall through to an overwrite.
func TestResolveAppliesEachPolicy(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "taken.txt", "original", 0o644)

	if got, err := Resolve(root, "free.txt", ""); err != nil || got != "free.txt" {
		t.Errorf("Resolve(free, \"\") = %q, %v; want free.txt, nil", got, err)
	}
	if _, err := Resolve(root, "taken.txt", Skip); !errors.Is(err, ErrSkipped) {
		t.Errorf("Resolve(taken, Skip) error = %v; want ErrSkipped", err)
	}
	if got, err := Resolve(root, "taken.txt", Overwrite); err != nil || got != "taken.txt" {
		t.Errorf("Resolve(taken, Overwrite) = %q, %v; want taken.txt, nil", got, err)
	}
	if got, err := Resolve(root, "taken.txt", KeepBoth); err != nil || got != "taken (2).txt" {
		t.Errorf("Resolve(taken, KeepBoth) = %q, %v; want \"taken (2).txt\"", got, err)
	}
	for _, p := range []Policy{"", "bogus"} {
		if got, err := Resolve(root, "taken.txt", p); err == nil {
			t.Errorf("Resolve(taken, %q) = %q, nil; want a refusal", p, got)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "taken.txt")); string(b) != "original" {
		t.Errorf("destination = %q; want it untouched", b)
	}
}

// The suffix goes before the extension, and a leading dot is not an extension.
func TestKeepBothNames(t *testing.T) {
	root, dir := openRoot(t)
	for _, c := range []struct{ existing, want string }{
		{"report.pdf", "report (2).pdf"},
		{"README", "README (2)"},
		{".env", ".env (2)"},
		{"sub/archive.tar.gz", "sub/archive.tar (2).gz"},
	} {
		writeFile(t, dir, c.existing, "x", 0o644)
		if got, err := Resolve(root, c.existing, KeepBoth); err != nil || got != c.want {
			t.Errorf("KeepBoth(%s) = %q, %v; want %q", c.existing, got, err, c.want)
		}
	}
	// A taken (2) moves on to (3).
	writeFile(t, dir, "report (2).pdf", "x", 0o644)
	if got, err := Resolve(root, "report.pdf", KeepBoth); err != nil || got != "report (3).pdf" {
		t.Errorf("KeepBoth with (2) taken = %q, %v; want \"report (3).pdf\"", got, err)
	}
}

// An overwrite replaces the content but keeps the destination's own mode: it
// must not be re-stamped with the configured FileMode.
func TestOverwriteCopyKeepsTheDestinationMode(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "src.txt", "new", 0o644)
	writeFile(t, dir, "dst.txt", "old content that is longer", 0o600)

	dest, err := Resolve(root, "dst.txt", Overwrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := CopyTree(root, "src.txt", dest, owner, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "dst.txt"))
	if err != nil || string(b) != "new" {
		t.Errorf("overwritten content = %q, %v; want \"new\" (truncated, not appended)", b, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "dst.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("overwritten mode = %#o; want 0600 kept, not the configured %#o", got, owner.FileMode)
	}

	// A fresh copy, by contrast, gets the configured mode.
	writeFile(t, dir, "private.txt", "p", 0o600)
	if err := CopyTree(root, "private.txt", "copy.txt", owner, nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "copy.txt")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("new copy mode = %v, %v; want 0644", fi.Mode().Perm(), err)
	}
}

// A symlink inside a copied tree is copied as a link, never followed.
func TestCopyTreeCopiesSymlinksAsLinks(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "tree/file.txt", "data", 0o644)
	if err := os.Symlink("file.txt", filepath.Join(dir, "tree", "link")); err != nil {
		t.Fatal(err)
	}
	if err := CopyTree(root, "tree", "copy", owner, nil); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(dir, "copy", "link"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("copied link mode = %v; want a symlink", fi.Mode())
	}
	if target, err := os.Readlink(filepath.Join(dir, "copy", "link")); err != nil || target != "file.txt" {
		t.Errorf("copied link target = %q, %v; want file.txt", target, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "copy", "file.txt")); err != nil || string(b) != "data" {
		t.Errorf("copied file = %q, %v", b, err)
	}
}
