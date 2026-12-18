package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/yundera/files/internal/config"
)

// The editor's statuses are what the UI branches on: 409 offers a reload, 422
// points at the YAML line, 413 and 415 explain why the file will not open.
// Each must survive the trip through the real router rather than collapse into
// a 500.
func TestTextEditorErrorsMapToTheirStatuses(t *testing.T) {
	root := t.TempDir()
	h := New(config.Config{DataRoot: root, PUID: -1, PGID: -1, DirMode: 0o755, FileMode: 0o644, EditMaxBytes: 64}, fstest.MapFS{})

	for name, body := range map[string]string{
		"bin.dat":   "hello\x00world",
		"big.txt":   strings.Repeat("x", 65),
		"stale.txt": "v1",
		"x.yml":     "a: 1\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	put := func(path, content string, base time.Time) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]any{"path": path, "content": content, "baseMtime": base})
		req := httptest.NewRequest(http.MethodPut, "/api/file/text", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json") // as web/src/lib/api.ts sends it
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, c := range []struct {
		name string
		rec  *httptest.ResponseRecorder
		want int
	}{
		{"read binary", get(t, h, "/api/file/text?path=/bin.dat"), http.StatusUnsupportedMediaType},
		{"read oversize", get(t, h, "/api/file/text?path=/big.txt"), http.StatusRequestEntityTooLarge},
		{"write stale", put("/stale.txt", "v2", time.Now().Add(-time.Hour)), http.StatusConflict},
		{"write over the edit cap", put("/new.txt", strings.Repeat("y", 65), time.Time{}), http.StatusRequestEntityTooLarge},
	} {
		if c.rec.Code != c.want {
			t.Errorf("%s = %d %s; want %d", c.name, c.rec.Code, c.rec.Body.String(), c.want)
		}
	}

	rec := put("/x.yml", "services:\n  web:\n   bad: [unclosed\n", time.Time{})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("write broken yaml = %d %s; want 422", rec.Code, rec.Body.String())
	}
	var se struct {
		Line int `json:"line"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &se); err != nil || se.Line <= 0 {
		t.Errorf("broken yaml body = %s; want a line > 0", rec.Body.String())
	}

	// None of the refused writes may have reached the disk.
	for name, want := range map[string]string{"stale.txt": "v1", "x.yml": "a: 1\n"} {
		if b, _ := os.ReadFile(filepath.Join(root, name)); string(b) != want {
			t.Errorf("%s = %q after a refused write; want %q", name, b, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Error("an over-cap write created the file")
	}
}
