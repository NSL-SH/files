package server

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A commit that fails must fail the final request, or the browser shows "done"
// for a file that never arrives. The status must be one tus-js-client does not
// retry by itself, and the staged upload must be gone: the client would take a
// complete one for a success on the next attempt.
func TestTusReportsAFailedCommit(t *testing.T) {
	h, root := newFSServer(t)
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	do := func(method, target, body string, header map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Tus-Resumable", "1.0.0")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodPost, "/api/tus/", "", map[string]string{
		"Upload-Length": "4",
		"Upload-Metadata": "filename " + b64("a.txt") + ",dest " + b64("/Documents") +
			",relativePath " + b64("sub/a.txt"),
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s; want 201", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	target := "/api/tus/" + loc[strings.LastIndexByte(loc, '/')+1:]

	// The parent folder becomes a file while the upload is in flight.
	if err := os.WriteFile(filepath.Join(root, "Documents", "sub"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = do(http.MethodPatch, target, "data", map[string]string{
		"Upload-Offset": "0", "Content-Type": "application/offset+octet-stream",
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("final chunk = %d %s; want 422", rec.Code, rec.Body.String())
	}
	if rec = do(http.MethodHead, target, "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("HEAD after a failed commit = %d; want 404 so a retry sends the file again", rec.Code)
	}
	staged, err := os.ReadDir(filepath.Join(root, "AppData", "files", "uploads"))
	if err != nil || len(staged) != 0 {
		t.Errorf("staging holds %d files, %v; want none", len(staged), err)
	}
}
