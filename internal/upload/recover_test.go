package upload

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	tus "github.com/tus/tusd/v2/pkg/handler"
)

// A process that stops between the last byte and the commit leaves a complete
// upload in staging. The client takes its offset for success and sends nothing
// more, so the next start has to commit it.
func TestStartupCommitsCompleteStagedUploads(t *testing.T) {
	m, root := newManager(t)
	staged := func(id string) string { return filepath.Join(m.cfg.UploadDir(), id) }
	stage := func(info tus.FileInfo, body string) {
		t.Helper()
		b, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged(info.ID), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged(info.ID+".info"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	to := func(dest, name string) tus.MetaData {
		return tus.MetaData{"dest": dest, "filename": name}
	}
	stage(tus.FileInfo{ID: "complete", Size: 8, MetaData: to("/Documents", "complete.txt")}, "abcdefgh")
	stage(tus.FileInfo{ID: "empty", Size: 0, MetaData: to("/Documents", "empty.txt")}, "")
	stage(tus.FileInfo{ID: "partial", Size: 8, MetaData: to("/Documents", "partial.txt")}, "abcd")
	stage(tus.FileInfo{ID: "deferred", SizeIsDeferred: true, MetaData: to("/Documents", "deferred.txt")}, "")
	stage(tus.FileInfo{ID: "refused", Size: 4, MetaData: to("/AppData/files", "refused.txt")}, "abcd")

	// The restart.
	if _, err := New(m.fs, m.cfg); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{"complete.txt": "abcdefgh", "empty.txt": ""} {
		got, err := os.ReadFile(filepath.Join(root, "Documents", name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"partial.txt", "deferred.txt"} {
		if _, err := os.Stat(filepath.Join(root, "Documents", name)); !os.IsNotExist(err) {
			t.Errorf("%s was committed before its upload was complete", name)
		}
	}
	// An unfinished upload stays resumable. One that cannot be committed is
	// dropped, as after a failed commit, so that the client sends it again.
	for id, want := range map[string]bool{
		"complete": false, "empty": false, "partial": true, "deferred": true, "refused": false,
	} {
		for _, n := range []string{id, id + ".info"} {
			_, err := os.Stat(staged(n))
			if got := err == nil; got != want {
				t.Errorf("staged %s kept = %v; want %v", n, got, want)
			}
		}
	}
}
