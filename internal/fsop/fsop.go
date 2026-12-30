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
	"syscall"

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
// prog is called during the fallback only, and can cancel it. It may be nil.
//
// On error the source is intact, unless the error is ErrSourceNotRemoved.
func Move(root *os.Root, srcRel, destRel string, o ownership.Owner, prog Progress) error {
	err := root.Rename(srcRel, destRel)
	if err == nil || !vfs.IsCrossDevice(err) {
		return err
	}
	return moveByCopy(root, srcRel, destRel, o, prog)
}

// moveByCopy is Move's fallback across a filesystem boundary. When the copy fails
// or is cancelled, it takes back what it created and nothing else (see undo).
func moveByCopy(root *os.Root, srcRel, destRel string, o ownership.Owner, prog Progress) error {
	parent, err := root.OpenRoot(path.Dir(destRel))
	if err != nil {
		return err
	}
	defer parent.Close()
	c := copier{root: root, o: o, preserve: true, prog: prog, track: true}
	if err := c.tree(srcRel, parent, path.Base(destRel)); err != nil {
		c.undo(parent)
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
	parent, err := root.OpenRoot(path.Dir(destRel))
	if err != nil {
		return err
	}
	defer parent.Close()
	name := path.Base(destRel)
	c := copier{root: root, o: o.In(parent, name), keepMode: o.Inherit, prog: prog}
	return c.tree(srcRel, parent, name)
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
	if err := Mkdir(root, rel, o); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// Mkdir creates the folder rel and stamps it with the owner and mode for its
// place. The error is fs.ErrExist when the name is taken.
//
// The parent is opened once, and everything after that goes through its handle:
// whoever owns the parent can swap any name on the way for a link while this
// runs, and the stamp must not land on the link's target.
func Mkdir(root *os.Root, rel string, o ownership.Owner) error {
	parent, err := root.OpenRoot(path.Dir(rel))
	if err != nil {
		return err
	}
	defer parent.Close()
	name := path.Base(rel)
	at := o.In(parent, name)
	d, err := makeDir(parent, name, at.DirMode)
	if err != nil {
		return err
	}
	defer d.Close()
	return stampDir(d, at.ApplyDir)
}

// makeDir creates the folder name in parent and opens it. The umask masks the
// mode, and the owner bits are forced on so that it can be opened and filled: the
// final mode is for stampDir.
func makeDir(parent *os.Root, name string, mode os.FileMode) (*os.Root, error) {
	if err := parent.Mkdir(name, mode.Perm()|0o700); err != nil {
		return nil, err
	}
	return openDir(parent, name)
}

// openDir opens the folder name in parent, and refuses a link to a folder.
// os.Root follows links that stay inside it, so the opened folder is compared with
// what the name itself refers to.
func openDir(parent *os.Root, name string) (*os.Root, error) {
	// Before the open too, because opening a named pipe blocks.
	if fi, err := parent.Lstat(name); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%q is not a folder", name)
	}
	d, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := d.Stat(".")
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	named, err := parent.Lstat(name)
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	if !named.IsDir() || !os.SameFile(named, opened) {
		_ = d.Close()
		return nil, fmt.Errorf("%q was replaced while it was being opened", name)
	}
	return d, nil
}

// stampDir hands the descriptor of an open folder to stamp.
func stampDir(d *os.Root, stamp func(*os.File)) error {
	f, err := d.Open(".")
	if err != nil {
		return err
	}
	stamp(f)
	return f.Close()
}

// copier is one CopyTree or one cross-filesystem Move.
type copier struct {
	root *os.Root // the source paths are relative to it
	o    ownership.Owner
	// keepMode keeps each source's permission bits; preserve also keeps its
	// owner, special bits and modification time.
	keepMode bool
	preserve bool
	prog     Progress
	done     int64

	// track records in made what the copy creates, for undo. dir is the folder
	// being filled, relative to the one the copy lands in.
	track bool
	made  []madeItem
	dir   string
}

// owner is what to stamp on the copy of src.
func (c *copier) owner(src os.FileInfo) ownership.Owner {
	o := c.o
	if c.keepMode {
		o.DirMode, o.FileMode = src.Mode().Perm(), src.Mode().Perm()
	}
	return o
}

// tree copies srcRel to name in the open folder parent. The destination is
// reached through folder handles rather than by path, so that no folder on the way
// can be swapped for a link during the copy.
func (c *copier) tree(srcRel string, parent *os.Root, name string) error {
	root := c.root
	fi, err := root.Lstat(srcRel)
	if err != nil {
		return err
	}

	switch {
	case fi.IsDir():
		o := c.owner(fi)
		d, err := makeDir(parent, name, o.DirMode)
		// A folder that was already there is merged into, and keeps its owner and
		// mode: copying onto /etc/nginx must not re-home it. A link to a folder is
		// refused: the copy would land in the link's target.
		created := err == nil
		if errors.Is(err, fs.ErrExist) {
			d, err = openDir(parent, name)
		}
		if err != nil {
			return err
		}
		defer d.Close()
		if created {
			if dfi, err := d.Stat("."); err == nil {
				c.record(name, stampOf(dfi))
			}
		}
		outside := c.dir
		c.dir = path.Join(outside, name)
		defer func() { c.dir = outside }()
		if !created {
			// With Inherit, what is new in this folder belongs to its owner, which
			// may not be the owner of the folder above.
			above := c.o
			c.o = c.o.In(d, name)
			defer func() { c.o = above }()
		}
		if created && !c.preserve {
			if err := stampDir(d, o.ApplyDir); err != nil {
				return err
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
		for _, child := range names {
			if err := c.tree(path.Join(srcRel, child), d, child); err != nil {
				return err
			}
		}
		// Last, because filling the folder changes its modification time.
		if created && c.preserve {
			if err := stampDir(d, func(f *os.File) { ownership.CaptureAll(fi).Restore(f) }); err != nil {
				return err
			}
			if err := d.Chtimes(".", fi.ModTime(), fi.ModTime()); err != nil {
				log.Printf("WARNING: cannot keep modification time of %s: %v", srcRel, err)
			}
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
		if err := parent.Symlink(target, name); err != nil {
			return err
		}
		uid, gid := c.o.UID, c.o.GID
		if c.preserve {
			p := ownership.Capture(fi)
			uid, gid = p.UID, p.GID
		}
		if uid >= 0 && gid >= 0 {
			// Logged for a move only, where the original owner is lost. In a plain
			// copy it would be one line per link wherever chown is not possible.
			if err := parent.Lchown(name, uid, gid); err != nil && c.preserve {
				log.Printf("WARNING: cannot keep ownership of %s: %v", srcRel, err)
			}
		}
		if c.track {
			if lfi, err := parent.Lstat(name); err == nil && lfi.Mode()&os.ModeSymlink != 0 {
				c.record(name, stampOf(lfi))
			}
		}
		return nil

	case !fi.Mode().IsRegular():
		// Opening a named pipe blocks until a writer appears, out of reach of
		// cancellation. An error rather than a skip: Move deletes the source
		// after a copy that reports success.
		return fmt.Errorf("cannot copy %q: it is a pipe, socket or device, %w", srcRel, vfs.ErrNotRegular)

	default:
		return c.file(fi, srcRel, parent, name)
	}
}

// openDest opens name in parent for writing, empty. saved is the ownership of the
// file that was already there, or zero for a new one.
//
// It never writes through a link: a link is replaced by a new file, because its
// target may be any file on the server.
func openDest(parent *os.Root, name string, perm os.FileMode) (dst *os.File, saved ownership.Preserved, err error) {
	dfi, err := parent.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, saved, err
	case dfi.Mode()&os.ModeSymlink != 0:
		if err := parent.Remove(name); err != nil {
			return nil, saved, err
		}
	case !dfi.Mode().IsRegular():
		return nil, saved, fmt.Errorf("cannot overwrite %q: %w", name, vfs.ErrNotRegular)
	default:
		// Truncated only once it is known to be the file Lstat saw. O_NONBLOCK in
		// case a named pipe took its place.
		dst, err := parent.OpenFile(name, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, saved, err
		}
		opened, err := dst.Stat()
		if err == nil && !os.SameFile(dfi, opened) {
			err = fmt.Errorf("%q was replaced while it was being opened", name)
		}
		if err == nil {
			err = dst.Truncate(0)
		}
		if err != nil {
			_ = dst.Close()
			return nil, saved, err
		}
		return dst, ownership.Capture(dfi), nil
	}
	dst, err = parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	return dst, saved, err
}

func (c *copier) file(fi os.FileInfo, srcRel string, parent *os.Root, name string) error {
	o := c.owner(fi)
	src, err := c.root.Open(srcRel)
	if err != nil {
		return err
	}
	defer src.Close()

	// saved is the destination's ownership from before the overwrite, which must
	// not re-home an existing file to PUID.
	//
	// A new file is owner-only until the final mode is applied below, so a private
	// file is never readable by others while it is being copied.
	dst, saved, err := openDest(parent, name, o.FileMode.Perm()&0o700)
	if err != nil {
		return err
	}
	// Guard for the error paths only; the success path closes explicitly below
	// and checks the result. A second Close is a harmless no-op error.
	defer dst.Close()

	// Only a file that was not there before is the copy's to take back.
	own := ownFile{f: dst, ours: c.track && saved == (ownership.Preserved{})}
	own.after()
	defer func() {
		if own.ours {
			c.record(name, own.last)
		}
	}()

	// Copy in chunks rather than io.Copy so progress and cancellation get a say
	// between chunks. 1 MiB is large enough that the syscall overhead is
	// irrelevant and small enough that a cancel is felt immediately.
	buf := make([]byte, 1<<20)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			own.before()
			_, werr := dst.Write(buf[:n])
			own.after()
			if werr != nil {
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

	own.before()
	if c.preserve {
		ownership.CaptureAll(fi).Restore(dst)
	} else if !saved.Restore(dst) {
		o.ApplyFile(dst)
	}
	own.after()
	// Some write failures (delayed-allocation ENOSPC/EDQUOT, NFS/SMB/FUSE
	// write-back) surface only at close. Ignoring them would report a truncated
	// copy as success, and Move would then delete the only good source.
	if err := dst.Close(); err != nil {
		return err
	}
	if c.preserve {
		if err := parent.Chtimes(name, fi.ModTime(), fi.ModTime()); err != nil {
			log.Printf("WARNING: cannot keep modification time of %s: %v", srcRel, err)
		}
	}
	own.closed(parent, name)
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
