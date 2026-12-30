package server

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A page reload can leave the old page's last chunk stalled on the network while
// the new page resumes the same upload. The store appends whatever arrives, so
// the stalled request must be cut off, or its late bytes end up in the file.
func TestTusResumeCutsOffAStalledChunk(t *testing.T) {
	h, root := newFSServer(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := &http.Client{Timeout: 10 * time.Second}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	do := func(method, target string, body io.Reader, header map[string]string) (*http.Response, error) {
		req, err := http.NewRequest(method, target, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Tus-Resumable", "1.0.0")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
		}
		return res, err
	}
	chunkAt := func(offset string) map[string]string {
		return map[string]string{"Upload-Offset": offset, "Content-Type": "application/offset+octet-stream"}
	}

	const content = "abcdefgh"
	res, err := do(http.MethodPost, srv.URL+"/api/tus/", nil, map[string]string{
		"Upload-Length":   strconv.Itoa(len(content)),
		"Upload-Metadata": "filename " + b64("resumed.txt") + ",dest " + b64("/Documents"),
	})
	if err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("create = %v, %v; want 201", res, err)
	}
	loc := res.Header.Get("Location")
	id := loc[strings.LastIndexByte(loc, '/')+1:]
	target := srv.URL + "/api/tus/" + id

	// The old page: half the content arrives, then the request stalls.
	pr, pw := io.Pipe()
	defer pw.Close()
	stalled := make(chan struct{})
	go func() {
		defer close(stalled)
		_, _ = do(http.MethodPatch, target, pr, chunkAt("0"))
	}()
	if _, err := io.WriteString(pw, content[:4]); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(root, "AppData", "files", "uploads", id)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if fi, err := os.Stat(staged); err == nil && fi.Size() == 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first half never reached the staging area")
		}
	}

	// The new page: ask for the offset and send the rest.
	res, err = do(http.MethodHead, target, nil, nil)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("HEAD = %v, %v; want 200", res, err)
	}
	offset := res.Header.Get("Upload-Offset")
	n, err := strconv.Atoi(offset)
	if err != nil || n != 4 {
		t.Fatalf("Upload-Offset = %q; want 4", offset)
	}
	res, err = do(http.MethodPatch, target, strings.NewReader(content[n:]), chunkAt(offset))
	if err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatalf("resumed chunk = %v, %v; want 204", res, err)
	}

	// The stalled request comes back to life. An error here is the point.
	_, _ = io.WriteString(pw, content[4:])
	_ = pw.Close()
	<-stalled

	got, err := os.ReadFile(filepath.Join(root, "Documents", "resumed.txt"))
	if err != nil || string(got) != content {
		t.Errorf("uploaded file = %q, %v; want %q", got, err, content)
	}
}
