package vfs

import (
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ".." after a linked folder means the parent of the folder the link leads to, as
// for the kernel, and not the folder that holds the link.
func TestResolveAppliesDotDotAfterALinkedFolder(t *testing.T) {
	t.Run("host root", func(t *testing.T) {
		f, root := newHost(t)
		put(t, root, "lib/x", "right")
		put(t, root, "var/lib/x", "wrong")
		link(t, "../run", filepath.Join(root, "var/run"))
		link(t, "/var/run/../lib/x", filepath.Join(root, "abs"))
		if got, err := f.Resolve("abs"); err != nil || got != "lib/x" {
			t.Errorf("Resolve = %q, %v; want lib/x", got, err)
		}
	})
	t.Run("data folder", func(t *testing.T) {
		f, root := newFS(t)
		put(t, root, "lib/x", "right")
		put(t, root, "var/lib/x", "wrong")
		put(t, root, "run/keep", "")
		link(t, "../run", filepath.Join(root, "var/run"))
		link(t, root+"/var/run/../lib/x", filepath.Join(root, "abs"))
		link(t, "/."+root+"//lib/./x", filepath.Join(root, "untidy"))
		link(t, root+"/../etc", filepath.Join(root, "out"))
		for _, in := range []string{"abs", "untidy"} {
			if got, err := f.Resolve(in); err != nil || got != "lib/x" {
				t.Errorf("Resolve(%s) = %q, %v; want lib/x", in, got, err)
			}
			kernel, err := os.ReadFile(filepath.Join(root, in))
			if err != nil || string(kernel) != "right" {
				t.Errorf("the kernel reads %q, %v through %s", kernel, err, in)
			}
		}
		if got, err := f.Resolve("out"); err == nil {
			t.Errorf("Resolve(out) = %q; want a refusal", got)
		}
	})
}
