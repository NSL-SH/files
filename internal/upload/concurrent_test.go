package upload

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	tus "github.com/tus/tusd/v2/pkg/handler"
)

// Uploads finish on parallel requests. Those with the same name must each get
// their own free name rather than rename over one another.
func TestConcurrentCommitsOfOneNameKeepEveryFile(t *testing.T) {
	m, root := newManager(t)
	const n = 50
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("upl%d", i)
		if err := os.WriteFile(filepath.Join(m.cfg.UploadDir(), id), []byte(id), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			info := tus.FileInfo{
				ID:       fmt.Sprintf("upl%d", i),
				MetaData: map[string]string{"dest": "/Documents", "filename": "same.txt"},
			}
			if err := m.commit(info); err != nil {
				t.Errorf("commit %s: %v", info.ID, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	entries, err := os.ReadDir(filepath.Join(root, "Documents"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != n {
		t.Errorf("%d files landed; want all %d", len(entries), n)
	}
}
