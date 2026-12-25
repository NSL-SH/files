//go:build unix

package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a named pipe blocks until a writer appears, so the read routes must
// refuse one up front rather than leave a goroutine stuck per request.
func TestReadRoutesRefuseNamedPipes(t *testing.T) {
	h, root := newFSServer(t)
	if err := syscall.Mkfifo(filepath.Join(root, "Documents", "pipe.txt"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	for _, route := range []string{"/api/fs/raw", "/api/file/text"} {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- get(t, h, route+"?path=/Documents/pipe.txt") }()
		select {
		case rec := <-done:
			if rec.Code != http.StatusUnsupportedMediaType {
				t.Errorf("%s on a named pipe = %d %s; want 415", route, rec.Code, rec.Body.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s blocked on a named pipe", route)
		}
	}
}
