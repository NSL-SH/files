package fsop

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"testing"
)

var errStop = errors.New("stop")

func wantBody(t *testing.T, dir, name, body string) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != body {
		t.Errorf("%s = %q, %v; want %q", name, b, err, body)
	}
}

// While a move copies, another move and an upload land in the same new folder.
// Stopping the first must take back its own files only.
func TestStoppedMoveKeepsWhatOthersPutInTheDestination(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "src/sub/a", "first a", 0o644)
	writeFile(t, dir, "src/sub/b", "first b", 0o644)
	writeFile(t, dir, "other/sub/moved", "second", 0o644)

	var copied []string
	err := moveByCopy(root, "src", "dst", owner, func(_ int64, cur string) error {
		copied = append(copied, path.Base(cur))
		if len(copied) == 1 {
			if err := moveByCopy(root, "other", "dst", owner, nil); err != nil {
				t.Errorf("second move: %v", err)
			}
			writeFile(t, dir, "dst/uploaded", "upload", 0o644)
			return nil
		}
		return errStop
	})
	if !errors.Is(err, errStop) {
		t.Fatalf("moveByCopy = %v; want the callback's error", err)
	}
	wantBody(t, dir, "dst/sub/moved", "second")
	wantBody(t, dir, "dst/uploaded", "upload")
	wantBody(t, dir, "src/sub/a", "first a")
	wantBody(t, dir, "src/sub/b", "first b")
	for _, name := range copied {
		if _, err := os.Lstat(filepath.Join(dir, "dst/sub", name)); !os.IsNotExist(err) {
			t.Errorf("partial copy of %s is still there: %v", name, err)
		}
	}
}

// A file of the copy that somebody has since replaced or rewritten is theirs,
// whether the copy had finished that file or was still writing it.
func TestStoppedMoveKeepsItsFilesThatOthersChanged(t *testing.T) {
	for how, change := range map[string]func(t *testing.T, dir, name string){
		"replaced": func(t *testing.T, dir, name string) {
			writeFile(t, dir, "new", "theirs", 0o644)
			if err := os.Rename(filepath.Join(dir, "new"), filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		},
		"rewritten": func(t *testing.T, dir, name string) {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("theirs"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for when, stopAt := range map[string]int{"while copied": 1, "after its copy": 2} {
			t.Run(how+" "+when, func(t *testing.T) {
				root, dir := openRoot(t)
				writeFile(t, dir, "src/a", "original a", 0o644)
				writeFile(t, dir, "src/b", "original b", 0o644)
				calls, first := 0, ""
				err := moveByCopy(root, "src", "dst", owner, func(_ int64, cur string) error {
					if calls++; calls == 1 {
						first = path.Join("dst", path.Base(cur))
					}
					if calls < stopAt {
						return nil
					}
					change(t, dir, first)
					return errStop
				})
				if !errors.Is(err, errStop) {
					t.Fatalf("moveByCopy = %v; want the callback's error", err)
				}
				wantBody(t, dir, first, "theirs")
				wantBody(t, dir, "src/a", "original a")
				wantBody(t, dir, "src/b", "original b")
			})
		}
	}
}

// With nobody else involved, nothing of the copy is left, links included.
func TestStoppedMoveLeavesNothingBehind(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "src/a", "a", 0o644)
	writeFile(t, dir, "src/sub/b", "b", 0o644)
	symlink(t, "a", dir, "src/link")
	calls := 0
	err := moveByCopy(root, "src", "dst", owner, func(int64, string) error {
		if calls++; calls == 2 {
			return errStop
		}
		return nil
	})
	if !errors.Is(err, errStop) {
		t.Fatalf("moveByCopy = %v; want the callback's error", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "dst")); !os.IsNotExist(err) {
		t.Errorf("the partial destination is still there: %v", err)
	}
}

// A folder that was there before the move stays, with its files.
func TestStoppedMergeKeepsTheExistingFolder(t *testing.T) {
	root, dir := openRoot(t)
	writeFile(t, dir, "src/a", "a", 0o644)
	writeFile(t, dir, "dst/kept", "kept", 0o644)
	err := moveByCopy(root, "src", "dst", owner, func(int64, string) error { return errStop })
	if !errors.Is(err, errStop) {
		t.Fatalf("moveByCopy = %v; want the callback's error", err)
	}
	wantBody(t, dir, "dst/kept", "kept")
	if _, err := os.Lstat(filepath.Join(dir, "dst/a")); !os.IsNotExist(err) {
		t.Errorf("the partial file is still there: %v", err)
	}
}
