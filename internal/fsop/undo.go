package fsop

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path"
	"syscall"
)

// stamp identifies a file and the state it was left in. The inode number alone is
// not enough: it is reused as soon as a file is deleted, and a file can be
// overwritten in place. For a folder only the identity is kept, because filling it
// changes the rest.
type stamp struct {
	dev, ino           uint64
	size, mtime, ctime int64
}

// stampOf returns the zero stamp when the platform does not say.
func stampOf(fi os.FileInfo) stamp {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return stamp{}
	}
	s := stamp{dev: uint64(st.Dev), ino: uint64(st.Ino)}
	if !fi.IsDir() {
		s.size, s.mtime, s.ctime = fi.Size(), fi.ModTime().UnixNano(), ctimeOf(st)
	}
	return s
}

// madeItem is something a copy created, at rel in the folder the copy lands in.
type madeItem struct {
	rel string
	as  stamp
}

// record notes that the copy created name in the current destination folder.
func (c *copier) record(name string, as stamp) {
	if c.track && as != (stamp{}) {
		c.made = append(c.made, madeItem{path.Join(c.dir, name), as})
	}
}

// undo removes what the copy created, newest first, so a folder comes after its
// contents. parent is the folder the copy landed in.
//
// The destination is in the user's tree, and others may have written there during
// the copy. So a file that is no longer as the copy left it stays, and so does a
// folder that is not empty: Remove, never RemoveAll.
func (c *copier) undo(parent *os.Root) {
	kept := 0
	// Only the first unexpected error is logged, so a large tree does not flood the log.
	var firstErr error
	var firstRel string
	for i := len(c.made) - 1; i >= 0; i-- {
		m := c.made[i]
		fi, err := parent.Lstat(m.rel)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil && stampOf(fi) == m.as {
			if err = parent.Remove(m.rel); err == nil {
				continue
			}
		}
		kept++
		// ErrExist also matches ENOTEMPTY: a folder that is not empty is expected.
		if err != nil && firstErr == nil && !errors.Is(err, fs.ErrExist) {
			firstErr, firstRel = err, m.rel
		}
	}
	if kept == 0 {
		return
	}
	if firstErr != nil {
		log.Printf("WARNING: move stopped: %d copied item(s) left in the destination, changed or used by others, or not removable; first error: cannot remove %s: %v", kept, firstRel, firstErr)
		return
	}
	log.Printf("move stopped: %d copied item(s) left in the destination, changed or used by others", kept)
}

// ownFile follows a file the copy created and is writing, to notice when somebody
// else writes to it, replaces it or deletes it. From then on it is not the copy's
// to remove.
type ownFile struct {
	f    *os.File
	last stamp
	ours bool
}

func (w *ownFile) now() stamp {
	fi, err := w.f.Stat()
	if err != nil {
		return stamp{}
	}
	return stampOf(fi)
}

// before is called ahead of each change the copy makes to the file.
func (w *ownFile) before() {
	if w.ours && w.now() != w.last {
		w.ours = false
	}
}

// after is called once that change is made.
func (w *ownFile) after() {
	if w.ours {
		w.last = w.now()
	}
}

// closed takes the final state from the name, once the file is closed and its
// modification time is set.
func (w *ownFile) closed(parent *os.Root, name string) {
	if !w.ours {
		return
	}
	fi, err := parent.Lstat(name)
	if err != nil {
		w.ours = false
		return
	}
	s := stampOf(fi)
	w.ours = s.dev == w.last.dev && s.ino == w.last.ino && s.size == w.last.size
	w.last = s
}
