// Package fsop holds the filesystem primitives shared by internal/trash and
// internal/jobs: conflict resolution, tree copying, and the move that survives a
// filesystem boundary.
package fsop

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/yundera/files/internal/ownership"
	"github.com/yundera/files/internal/vfs"
)

// Policy decides what happens when a destination already exists.
// The three values match CasaOS's paste menu.
type Policy string

const (
	// Skip leaves the existing file and reports the item as skipped.
	Skip Policy = "skip"
	// Overwrite replaces the destination, preserving ITS ownership and mode
	// (see internal/ownership — an overwrite is not a create).
	Overwrite Policy = "overwrite"
	// KeepBoth renames the incoming item to "name (2).ext".
	KeepBoth Policy = "keepBoth"
)

// ErrSkipped reports that an item was deliberately not written.
var ErrSkipped = errors.New("skipped")

// ErrSourceNotRemoved reports a Move whose copy is complete but whose source
// could not be fully removed. Part of the source may already be gone, so the
// destination may be the only complete copy and must not be cleaned up.
var ErrSourceNotRemoved = errors.New("copied, but the original could not be fully removed")

// Resolve applies the policy to a destination that may already exist, returning
// the path actually to write. It works on root-relative paths.
func Resolve(root *os.Root, destRel string, policy Policy) (string, error) {
	if _, err := root.Lstat(destRel); errors.Is(err, fs.ErrNotExist) {
		return destRel, nil
	} else if err != nil {
		return "", err
	}
	switch policy {
	case Skip:
		return "", ErrSkipped
	case Overwrite:
		return destRel, nil
	case KeepBoth:
		return uniqueName(root, destRel)
	default:
		// An unknown policy must not silently overwrite. Refusing is the only
		// safe default when the caller's intent is unreadable.
		return "", fmt.Errorf("destination exists and no conflict policy was given")
	}
}

// uniqueName finds "name (2).ext", "name (3).ext" and so on.
//
// The suffix goes before the extension, not after, so "report (2).pdf" still
// opens as a PDF. Appending after would produce "report.pdf (2)", which most
// systems treat as extensionless.
func uniqueName(root *os.Root, destRel string) (string, error) {
	dir, base := path.Split(destRel)
	stem, ext := base, ""
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		stem, ext = base[:i], base[i:]
	}
	for n := 2; n < 1000; n++ {
		cand := dir + stem + " (" + strconv.Itoa(n) + ")" + ext
		if _, err := root.Lstat(cand); errors.Is(err, fs.ErrNotExist) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("could not find a free name for %q", base)
}

// Move renames srcRel to destRel, falling back to copy-then-delete when the two
// are on different filesystems.
//
// On today's PCS boxes the fallback never runs: /DATA is a plain directory on
// the root volume, not a mountpoint (verified on holyhorse and wisera). That is
// an observation about the current layout, not a guarantee — a future PCS with
// /DATA on its own volume would otherwise make every delete-to-trash fail with
// EXDEV. One helper, used by trash, move and the upload commit, so the fallback
// exists in exactly one place.
//
// It does run in HostRoot mode, on a server with more than one disk. The fallback
// keeps owner, mode and modification time, as the rename would: a trashed
// /etc/shadow must not turn into a readable file. Hardlinks, ACLs and extended
// attributes are not carried over.
//
// On error the source is intact, unless the error is ErrSourceNotRemoved.
func Move(root *os.Root, srcRel, destRel string, o ownership.Owner) error {
	err := root.Rename(srcRel, destRel)
	if err == nil || !vfs.IsCrossDevice(err) {
		return err
	}
	return moveByCopy(root, srcRel, destRel, o)
}

// moveByCopy is Move's fallback across a filesystem boundary.
func moveByCopy(root *os.Root, srcRel, destRel string, o ownership.Owner) error {
	c := copier{root: root, o: o, preserve: true}
	if err := c.tree(srcRel, destRel); err != nil {
		return err
	}
	if err := root.RemoveAll(srcRel); err != nil {
		return fmt.Errorf("%w: %w", ErrSourceNotRemoved, err)
	}
	return nil
}

// Progress is called after each item with the bytes copied so far. It may be
// nil. Returning a non-nil error cancels the copy — this is how job
// cancellation reaches the inner loop.
type Progress func(done int64, currentPath string) error

// CopyTree copies a file or a whole directory.
//
// Everything it creates is stamped with the configured owner and mode: a copy is
// a new inode, so it belongs to PUID:PGID regardless of what the source was
// owned by. (A MOVE, by contrast, keeps the original ownership — it is the same
// inode.)
//
// In HostRoot mode (Owner.Inherit) it behaves like cp instead: the copy belongs to
// the owner of the folder it lands in and keeps its own permission bits, so a
// script stays executable and a private key stays private.
func CopyTree(root *os.Root, srcRel, destRel string, o ownership.Owner, prog Progress) error {
	c := copier{root: root, o: o.In(root, destRel), keepMode: o.Inherit, prog: prog}
	return c.tree(srcRel, destRel)
}

// MkdirAll creates rel and any missing parent, stamping only what it creates.
// os.Root.MkdirAll alone leaves the new directories owned by this process.
func MkdirAll(root *os.Root, rel string, o ownership.Owner) error {
	if rel == "." || rel == "/" || rel == "" {
		return nil
	}
	if fi, err := root.Stat(rel); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("%q is not a folder", path.Base(rel))
		}
		return nil
	}
	if err := MkdirAll(root, path.Dir(rel), o); err != nil {
		return err
	}
	at := o.In(root, rel)
	if err := root.Mkdir(rel, at.DirMode.Perm()); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	if d, err := root.Open(rel); err == nil {
		at.ApplyDir(d)
		_ = d.Close()
	}
	return nil
}

// copier is one CopyTree or one cross-filesystem Move.
type copier struct {
	root *os.Root
	o    ownership.Owner
	// keepMode keeps each source's permission bits; preserve also keeps its
	// owner, special bits and modification time.
	keepMode bool
	preserve bool
	prog     Progress
	done     int64
}

// owner is what to stamp on the copy of src.
func (c *copier) owner(src os.FileInfo) ownership.Owner {
	o := c.o
	if c.keepMode {
		o.DirMode, o.FileMode = src.Mode().Perm(), src.Mode().Perm()
	}
	return o
}

func (c *copier) tree(srcRel, destRel string) error {
	root := c.root
	fi, err := root.Lstat(srcRel)
	if err != nil {
		return err
	}

	switch {
	case fi.IsDir():
		o := c.owner(fi)
		err := root.Mkdir(destRel, o.DirMode.Perm()|0o700)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		// A folder that was already there is merged into, and keeps its owner and
		// mode: copying onto /etc/nginx must not re-home it.
		created := err == nil
		if created && !c.preserve {
			if d, err := root.Open(destRel); err != nil {
				log.Printf("WARNING: cannot set ownership on %s: %v", destRel, err)
			} else {
				o.ApplyDir(d)
				_ = d.Close()
			}
		}
		dir, err := root.Open(srcRel)
		if err != nil {
			return err
		}
		names, err := dir.Readdirnames(-1)
		_ = dir.Close()
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := c.tree(path.Join(srcRel, name), path.Join(destRel, name)); err != nil {
				return err
			}
		}
		// Last, because filling the folder changes its modification time.
		if created && c.preserve {
			if d, err := root.Open(destRel); err == nil {
				ownership.CaptureAll(fi).Restore(d)
				_ = d.Close()
			}
			_ = root.Chtimes(destRel, fi.ModTime(), fi.ModTime())
		}
		return nil

	case fi.Mode()&os.ModeSymlink != 0:
		// A symlink is copied as a link, not as its contents. Following it would
		// silently turn one link into a full second copy of a large tree, and
		// could duplicate data from outside the selection.
		target, err := root.Readlink(srcRel)
		if err != nil {
			return err
		}
		if err := root.Symlink(target, destRel); err != nil {
			return err
		}
		uid, gid := c.o.UID, c.o.GID
		if c.preserve {
			p := ownership.Capture(fi)
			uid, gid = p.UID, p.GID
		}
		if uid >= 0 && gid >= 0 {
			_ = root.Lchown(destRel, uid, gid)
		}
		return nil

	case !fi.Mode().IsRegular():
		// Opening a named pipe blocks until a writer appears, out of reach of
		// cancellation. An error rather than a skip: Move deletes the source
		// after a copy that reports success.
		return fmt.Errorf("cannot copy %q: it is a pipe, socket or device, %w", srcRel, vfs.ErrNotRegular)

	default:
		return c.file(fi, srcRel, destRel)
	}
}

func (c *copier) file(fi os.FileInfo, srcRel, destRel string) error {
	root, o := c.root, c.owner(fi)
	src, err := root.Open(srcRel)
	if err != nil {
		return err
	}
	defer src.Close()

	// Capture the destination's ownership BEFORE truncating it: an overwrite
	// must not re-home an existing file to PUID.
	var saved ownership.Preserved
	if dfi, err := root.Lstat(destRel); err == nil {
		saved = ownership.Capture(dfi)
	}

	// Owner-only until the final mode is applied below, so a private file is never
	// readable by others while it is being copied.
	dst, err := root.OpenFile(destRel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, o.FileMode.Perm()&0o700)
	if err != nil {
		return err
	}
	// Guard for the error paths only; the success path closes explicitly below
	// and checks the result. A second Close is a harmless no-op error.
	defer dst.Close()

	// Copy in chunks rather than io.Copy so progress and cancellation get a say
	// between chunks. 1 MiB is large enough that the syscall overhead is
	// irrelevant and small enough that a cancel is felt immediately.
	buf := make([]byte, 1<<20)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			c.done += int64(n)
			if c.prog != nil {
				if err := c.prog(c.done, srcRel); err != nil {
					return err
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}

	if c.preserve {
		ownership.CaptureAll(fi).Restore(dst)
	} else if !saved.Restore(dst) {
		o.ApplyFile(dst)
	}
	// Some write failures (delayed-allocation ENOSPC/EDQUOT, NFS/SMB/FUSE
	// write-back) surface only at close. Ignoring them would report a truncated
	// copy as success, and Move would then delete the only good source.
	if err := dst.Close(); err != nil {
		return err
	}
	if c.preserve {
		_ = root.Chtimes(destRel, fi.ModTime(), fi.ModTime())
	}
	return nil
}

// TreeSize walks a path and returns its total apparent size and file count.
//
// Used before a delete so the trash can report how much space it is holding. It
// makes deleting a huge directory O(n) where the rename itself is O(1) — a walk
// is still far cheaper than a copy, and without it the Trash view cannot tell
// the user where their disk went.
func TreeSize(root *os.Root, rel string) (size int64, count int) {
	fi, err := root.Lstat(rel)
	if err != nil {
		return 0, 0
	}
	if !fi.IsDir() {
		return fi.Size(), 1
	}
	dir, err := root.Open(rel)
	if err != nil {
		return 0, 0
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return 0, 0
	}
	for _, name := range names {
		s, c := TreeSize(root, path.Join(rel, name))
		size += s
		count += c
	}
	return size, count + 1
}
