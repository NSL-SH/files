package server

import (
	"bytes"
	"image"
	"image/png"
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

// An image behind a link gets a thumbnail however the link is written, and a new
// one when the image changes, although the link itself does not.
func TestHostRootThumbnailsFollowLinks(t *testing.T) {
	h, root := newHostServer(t)
	if err := os.MkdirAll(filepath.Join(root, "mnt/hdd"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeImage := func(w, h int) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "mnt/hdd/a.png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{
		"abs.png": "/mnt/hdd/a.png",
		"rel.png": "../../mnt/hdd/a.png",
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.Symlink(target, filepath.Join(root, "DATA/Documents", name)); err != nil {
				t.Fatal(err)
			}
			url := "/api/fs/thumb?path=/DATA/Documents/" + name
			writeImage(16, 16)
			code, first := call(t, h, http.MethodGet, url)
			if code != http.StatusOK {
				t.Fatalf("thumb = %d %s; want 200", code, first)
			}
			writeImage(64, 32)
			code, second := call(t, h, http.MethodGet, url)
			if code != http.StatusOK {
				t.Fatalf("thumb after the image changed = %d %s; want 200", code, second)
			}
			if first == second {
				t.Error("changing the linked image returned its old thumbnail")
			}
		})
	}
}
