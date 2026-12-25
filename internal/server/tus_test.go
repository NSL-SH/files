package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tusd joins the upload id onto the staging dir and trusts the data path in the
// .info file it finds there. An id that escapes staging therefore lets a user's
// own .info file name any file on the host, so such ids must never reach tusd.
func TestTusRefusesIDsThatEscapeStaging(t *testing.T) {
	for _, method := range []string{http.MethodHead, http.MethodPatch, http.MethodDelete} {
		for _, id := range []string{
			"..%2F..%2F..%2FDocuments%2Fevil",
			"%2e%2e%2f%2e%2e%2f%2e%2e%2fDocuments%2fevil",
			"%2F..%2F..%2F..%2FDocuments%2Fevil",
			"..",
		} {
			t.Run(method+" "+id, func(t *testing.T) {
				h, root := newFSServer(t)
				victim := filepath.Join(t.TempDir(), "victim")
				if err := os.WriteFile(victim, []byte("secret"), 0o644); err != nil {
					t.Fatal(err)
				}
				info, err := json.Marshal(map[string]any{
					"ID":      "evil",
					"Size":    100,
					"Storage": map[string]string{"Type": "filestore", "Path": victim},
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "Documents", "evil.info"), info, 0o644); err != nil {
					t.Fatal(err)
				}

				req := httptest.NewRequest(method, "/api/tus/"+id, strings.NewReader("PWNED"))
				req.Header.Set("Tus-Resumable", "1.0.0")
				req.Header.Set("Upload-Offset", "6")
				req.Header.Set("Content-Type", "application/offset+octet-stream")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				if rec.Code != http.StatusNotFound {
					t.Errorf("status = %d %s; want 404", rec.Code, rec.Body.String())
				}
				if b, err := os.ReadFile(victim); err != nil || string(b) != "secret" {
					t.Errorf("file outside the data root = %q, %v; want it untouched", b, err)
				}
			})
		}
	}
}
