package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A data folder kept on another disk is often a link. It opens like a folder, so
// the sidebar offers it; a link that leads nowhere or to a file is left out.
func TestHostRootShortcutsIncludeLinkedFolders(t *testing.T) {
	h, root := newHostServer(t)
	if err := os.MkdirAll(filepath.Join(root, "mnt/hdd/Media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mnt/file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for at, target := range map[string]string{
		"DATA/Media":     "/mnt/hdd/Media",
		"DATA/Downloads": "/mnt/missing",
		"root":           "/mnt/file",
	} {
		if err := os.Symlink(target, filepath.Join(root, at)); err != nil {
			t.Fatal(err)
		}
	}
	_, body := call(t, h, http.MethodGet, "/api/config")
	if !strings.Contains(body, `"/DATA/Media"`) {
		t.Errorf("config lacks the linked folder: %s", body)
	}
	for _, not := range []string{`"/DATA/Downloads"`, `"/root"`} {
		if strings.Contains(body, not) {
			t.Errorf("config offers %s, which is not a folder: %s", not, body)
		}
	}
}
