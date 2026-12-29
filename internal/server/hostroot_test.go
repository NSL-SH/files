package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/yundera/files/internal/config"
)

func newHostServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"etc", "usr/bin", "DATA/Documents", "DATA/AppData/filesroot"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return New(config.Config{
		DataRoot: root, HostRoot: true, HostDataDir: "/DATA",
		StateDirPath: filepath.Join(root, "DATA/AppData/filesroot"),
		PUID:         -1, PGID: -1, DirMode: 0o700, FileMode: 0o600, EditMaxBytes: 1 << 20,
	}, fstest.MapFS{}), root
}

func TestHostRootShortcutsExist(t *testing.T) {
	h, _ := newHostServer(t)
	_, body := call(t, h, http.MethodGet, "/api/config")
	for _, want := range []string{`"hostRoot":true`, `"/etc"`, `"/DATA/Documents"`} {
		if !strings.Contains(body, want) {
			t.Errorf("config lacks %s: %s", want, body)
		}
	}
	if strings.Contains(body, "/DATA/Media") {
		t.Errorf("config offers a folder that is not there: %s", body)
	}
}

func TestHostRootRefusesToDeleteSystemFolders(t *testing.T) {
	h, root := newHostServer(t)
	for path, body := range map[string]string{
		"/api/fs/delete": `{"paths":["/etc"]}`,
		"/api/fs/move":   `{"sources":["/usr"],"dest":"/DATA/Documents"}`,
		"/api/fs/rename": `{"path":"/etc","newName":"etc2"}`,
	} {
		if rec := post(t, h, path, body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d %s; want 403", path, body, rec.Code, rec.Body)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "etc")); err != nil {
		t.Error(err)
	}
}

// Saving through a link must change the file it leads to, not replace the link.
func TestHostRootEditsThroughALink(t *testing.T) {
	h, root := newHostServer(t)
	real := filepath.Join(root, "usr/app.conf")
	if err := os.WriteFile(real, []byte("a"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/app.conf", filepath.Join(root, "etc/app.conf")); err != nil {
		t.Fatal(err)
	}
	if code, body := call(t, h, http.MethodGet, "/api/file/text?path=/etc/app.conf"); code != 200 {
		t.Fatalf("read = %d %s", code, body)
	}
	req, _ := http.NewRequest(http.MethodPut, "/api/file/text", strings.NewReader(`{"path":"/etc/app.conf","content":"b"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("write = %d %s", rec.Code, rec.Body)
	}
	if b, _ := os.ReadFile(real); string(b) != "b" {
		t.Errorf("target = %q", b)
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o640 {
		t.Errorf("target mode = %v", fi.Mode())
	}
	if fi, _ := os.Lstat(filepath.Join(root, "etc/app.conf")); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file")
	}
}
