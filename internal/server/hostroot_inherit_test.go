package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wantMode(t *testing.T, p string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Error(err)
		return
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s mode = %#o; want %#o", filepath.Base(p), got, want)
	}
}

// On a whole server, new files belong to the folder they are made in. The
// configured modes are 0700 and 0600, so a 0750 parent shows which one was used
// without needing root.
func TestHostRootCreatesWithTheParentsMode(t *testing.T) {
	h, root := newHostServer(t)
	docs := filepath.Join(root, "DATA/Documents")
	if err := os.Chmod(docs, 0o750); err != nil {
		t.Fatal(err)
	}

	if rec := post(t, h, "/api/fs/mkdir", `{"path":"/DATA/Documents","name":"folder"}`); rec.Code != http.StatusOK {
		t.Fatalf("mkdir = %d %s", rec.Code, rec.Body)
	}
	wantMode(t, filepath.Join(docs, "folder"), 0o750)

	if rec := post(t, h, "/api/fs/touch", `{"path":"/DATA/Documents","name":"touched.txt"}`); rec.Code != http.StatusOK {
		t.Fatalf("touch = %d %s", rec.Code, rec.Body)
	}
	wantMode(t, filepath.Join(docs, "touched.txt"), 0o640)

	req := httptest.NewRequest(http.MethodPut, "/api/file/text", strings.NewReader(`{"path":"/DATA/Documents/saved.txt","content":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rec.Code, rec.Body)
	}
	wantMode(t, filepath.Join(docs, "saved.txt"), 0o640)
}

// The same for an upload, including a folder that a folder drop brings along.
func TestHostRootUploadsWithTheParentsMode(t *testing.T) {
	h, root := newHostServer(t)
	docs := filepath.Join(root, "DATA/Documents")
	if err := os.Chmod(docs, 0o750); err != nil {
		t.Fatal(err)
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	req := httptest.NewRequest(http.MethodPost, "/api/tus/", nil)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", "4")
	req.Header.Set("Upload-Metadata", "filename "+b64("up.txt")+",dest "+b64("/DATA/Documents")+
		",relativePath "+b64("dropped/up.txt"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s; want 201", rec.Code, rec.Body)
	}
	loc := rec.Header().Get("Location")

	req = httptest.NewRequest(http.MethodPatch, "/api/tus/"+loc[strings.LastIndexByte(loc, '/')+1:], strings.NewReader("data"))
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Offset", "0")
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("chunk = %d %s; want 204", rec.Code, rec.Body)
	}

	wantMode(t, filepath.Join(docs, "dropped"), 0o750)
	wantMode(t, filepath.Join(docs, "dropped/up.txt"), 0o640)
}

// A restore recreates a parent that is gone, and that folder too belongs to the
// one it is made in.
func TestHostRootRestoreRecreatesTheParentWithItsParentsMode(t *testing.T) {
	h, root := newHostServer(t)
	docs := filepath.Join(root, "DATA/Documents")
	old := filepath.Join(docs, "old")
	if err := os.Mkdir(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(docs, 0o750); err != nil {
		t.Fatal(err)
	}

	if rec := post(t, h, "/api/fs/delete", `{"paths":["/DATA/Documents/old/note.txt"]}`); rec.Code != http.StatusAccepted {
		t.Fatalf("delete = %d %s; want 202", rec.Code, rec.Body)
	}
	awaitJobs(t, h)
	// Not RemoveAll: this fails if the note is still there.
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}

	var trash struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(get(t, h, "/api/trash").Body.Bytes(), &trash); err != nil {
		t.Fatal(err)
	}
	if len(trash.Items) != 1 {
		t.Fatalf("trash = %+v; want the deleted file", trash)
	}
	if rec := post(t, h, "/api/trash/restore", `{"ids":["`+trash.Items[0].ID+`"],"conflict":"skip"}`); rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body)
	}

	if b, err := os.ReadFile(filepath.Join(old, "note.txt")); err != nil || string(b) != "hello" {
		t.Errorf("restored file = %q, %v", b, err)
	}
	wantMode(t, old, 0o750)
}
