// Package vfs is the filesystem boundary.
//
// THIS IS THE ONLY PACKAGE IN THE REPO THAT MAY CALL os.* ON A USER-SUPPLIED
// PATH. Every handler takes a *virtual path* — a slash-separated, absolute-
// looking string like "/Documents/notes/todo.md" — and hands it here. Nothing
// else ever joins a user string onto the data root.
//
// The confinement is built on os.Root (Go 1.24+), which resolves every path
// component inside an opened directory and refuses to leave it. That is what
// makes "../../etc", an absolute path, a symlink pointing outside the root, and
// a symlink RACED INTO PLACE between the check and the open all fail at the
// syscall layer rather than at a string test we have to get right. The race is
// the reason for os.Root over filepath.Clean plus a prefix check: the latter is
// what packages/maison does, and it is correct there only because the paths it
// checks are operator-supplied, not attacker-supplied.
//
// Note what os.Root does NOT do, per its own documentation: it does not stop
// traversal across filesystem boundaries, bind mounts, /proc, or device files
// that happen to live under the root. "Confined to DATA_ROOT" here means
// confined by path, not confined by device.
package vfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/yundera/files/internal/config"
)

var (
	// ErrInvalidPath is returned for anything that is not a well-formed virtual
	// path: a traversal, a NUL byte, invalid UTF-8.
	ErrInvalidPath = errors.New("invalid path")

	// ErrHidden is returned for a path inside the app's own state directory.
	// Kept distinct from ErrInvalidPath so a handler can answer 404 rather than
	// 400 — the state dir should look absent, not rejected.
	ErrHidden = errors.New("path is not available")

	// ErrNotRegular is returned by Open for a named pipe, socket or device.
	ErrNotRegular = errors.New("not a regular file")

	// ErrProtected is returned for a move, rename or delete that would break the
	// server or this app.
	ErrProtected = errors.New("this folder is part of the system and cannot be moved, renamed or deleted")
)

// pseudo are the kernel's own trees. In HostRoot mode they are left out: they are
// not files on a disk, and reading or walking them has side effects.
var pseudo = map[string]bool{"proc": true, "sys": true, "dev": true}

// system are the top-level directories a server does not run without. A
// delete-to-trash of /usr is one rename, and nothing would be left to undo it.
var system = map[string]bool{
	"bin": true, "boot": true, "etc": true, "home": true, "lib": true, "lib32": true,
	"lib64": true, "libx32": true, "media": true, "mnt": true, "opt": true, "root": true,
	"run": true, "sbin": true, "srv": true, "tmp": true, "usr": true, "var": true,
}

// FS is a confined view of one directory tree.
type FS struct {
	root *os.Root

	// stateRel is the state directory expressed relative to the data root, e.g.
	// "AppData/files".
	stateRel string

	// hostRoot, dataRel: see config.HostRoot and config.HostDataDir.
	hostRoot bool
	dataRel  string

	// linkBase is the path an absolute symlink's target is written from.
	linkBase string
}

// New opens the data root. It fails if the root is missing or is not a
// directory — unlike the rest of the server, which tolerates a broken config,
// because every operation in this package is meaningless without it.
func New(cfg config.Config) (*FS, error) {
	if !cfg.StateDirInsideRoot() {
		return nil, fmt.Errorf("state dir %q must be a subdirectory of data root %q",
			cfg.StateDir(), cfg.DataRoot)
	}
	root, err := os.OpenRoot(cfg.DataRoot)
	if err != nil {
		return nil, fmt.Errorf("open data root: %w", err)
	}
	rel, err := filepath.Rel(filepath.Clean(cfg.DataRoot), filepath.Clean(cfg.StateDir()))
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("locate state dir: %w", err)
	}
	f := &FS{root: root, stateRel: filepath.ToSlash(rel), hostRoot: cfg.HostRoot}
	f.linkBase = path.Clean(filepath.ToSlash(cfg.DataRoot))
	if cfg.HostRoot {
		f.linkBase = "/"
		f.dataRel = strings.Trim(path.Clean("/"+cfg.HostDataDir), "/")
	}
	return f, nil
}

// Close releases the root descriptor.
func (f *FS) Close() error { return f.root.Close() }

// Clean validates a virtual path and returns it as a root-relative path suitable
// for the os.Root methods. The root itself is ".".
//
// os.Root would reject a traversal on its own; this exists so the rejection is a
// clear 400 with a stable error rather than a raw syscall error, and so every
// caller gets the same normalisation.
func (f *FS) Clean(virtual string) (string, error) {
	if strings.ContainsRune(virtual, 0) {
		return "", fmt.Errorf("%w: contains a NUL byte", ErrInvalidPath)
	}
	if !utf8.ValidString(virtual) {
		return "", fmt.Errorf("%w: not valid UTF-8", ErrInvalidPath)
	}
	// Backslash is refused rather than guessed at. On Linux it is a legal
	// filename character, so silently treating it as a separator would make
	// "a\b" ambiguous between one file and two.
	if strings.ContainsRune(virtual, '\\') {
		return "", fmt.Errorf("%w: contains a backslash", ErrInvalidPath)
	}

	// A ".." segment is REJECTED, not resolved.
	//
	// path.Clean on a rooted path would absorb it — Clean("/../etc/passwd") is
	// "/etc/passwd" — which is safe, in that the result still cannot leave the
	// root. It is nonetheless the wrong behaviour here: it answers a traversal
	// attempt with a 200 for some other file instead of a 400, so an attacker
	// probing the boundary gets useful content and the attempt leaves no
	// distinguishable trace in the logs. No legitimate client sends "..": the UI
	// builds every path from the breadcrumb it was given.
	//
	// "." segments are harmless and are collapsed by the Clean below.
	for _, seg := range strings.Split(virtual, "/") {
		if seg == ".." {
			return "", fmt.Errorf(`%w: contains a ".." segment`, ErrInvalidPath)
		}
	}

	p := path.Clean("/" + strings.TrimPrefix(virtual, "/"))
	rel := strings.TrimPrefix(p, "/")
	if rel == "" {
		rel = "."
	}
	// Belt and braces: after the segment scan and the Clean, a leading ".."
	// cannot survive. This is the assertion that catches a future change to the
	// normalisation above, and it costs nothing.
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%w: escapes the data root", ErrInvalidPath)
	}
	if f.hidden(rel) {
		return "", fmt.Errorf("%w: %s", ErrHidden, virtual)
	}
	return rel, nil
}

// hidden reports whether rel is the state directory or lives inside it.
//
// Filtering at this chokepoint rather than in each handler is deliberate: there
// are too many handlers to remember, and the consequences of a leak are
// concrete — a user can browse into their own trash, delete a trashed item into
// the trash a second time, or drop a file into the tus staging area that the GC
// then eats.
func (f *FS) hidden(rel string) bool {
	if first, _, _ := strings.Cut(rel, "/"); f.hostRoot && pseudo[first] {
		return true
	}
	if f.stateRel == "" || f.stateRel == "." {
		return false
	}
	return rel == f.stateRel || strings.HasPrefix(rel, f.stateRel+"/")
}

// Hidden reports whether a root-relative path addresses the app's own state
// directory. Exported for the listing code, which must skip such an entry
// rather than fail on it.
func (f *FS) Hidden(rel string) bool { return f.hidden(rel) }

// Protected refuses a move, rename or delete of rel when it holds this app's own
// state or, in HostRoot mode, when it is one of the system's top-level
// directories or the data folder.
func (f *FS) Protected(rel string) error {
	if strings.HasPrefix(f.stateRel, rel+"/") {
		return ErrProtected
	}
	if f.hostRoot && (system[rel] || rel == f.dataRel) {
		return ErrProtected
	}
	return nil
}

// maxLinks bounds Resolve, like the kernel's own limit.
const maxLinks = 40

// Resolve follows every symlink in rel and returns the real root-relative path.
//
// os.Root follows a relative link but refuses every absolute one, and servers are
// full of those (/etc/alternatives, /var/run). The target is written as the host
// spells it, so it is mapped back into the tree: from "/" in HostRoot mode, from
// the data root's own path otherwise. A target outside the tree is an error.
//
// This only picks a path. The open that follows still goes through os.Root, so a
// link swapped in afterwards cannot lead out.
func (f *FS) Resolve(rel string) (string, error) {
	todo := strings.Split(rel, "/")
	done := "."
	links := 0
	for len(todo) > 0 {
		seg := todo[0]
		todo = todo[1:]
		switch seg {
		case "", ".":
			continue
		case "..":
			if done == "." && !f.hostRoot {
				return "", fmt.Errorf("%w: the link leads outside the data folder", ErrInvalidPath)
			}
			done = path.Dir(done)
			continue
		}
		next := path.Join(done, seg)
		if f.hidden(next) {
			return "", fmt.Errorf("%w: /%s", ErrHidden, next)
		}
		fi, err := f.root.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) && len(todo) == 0 {
			return next, nil // the caller may be about to create it
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			done = next
			continue
		}
		if links++; links > maxLinks {
			return "", fmt.Errorf("%w: too many links", ErrInvalidPath)
		}
		target, err := f.root.Readlink(next)
		if err != nil {
			return "", err
		}
		// Never path.Clean the target: that removes "x/.." as text, while the
		// kernel applies ".." to the folder x leads to when x is a link. The loop
		// does the same, one segment at a time.
		segs := strings.Split(target, "/")
		if path.IsAbs(target) {
			if segs, err = f.insideBase(segs); err != nil {
				return "", err
			}
			done = "."
		}
		todo = append(segs, todo...)
	}
	return done, nil
}

// insideBase takes the segments of an absolute link target and returns those below
// linkBase. A target that does not start with linkBase is an error.
func (f *FS) insideBase(segs []string) ([]string, error) {
	if f.linkBase == "/" {
		return segs, nil
	}
	// Doubled slashes and "." mean nothing and must not defeat the comparison. The
	// first segment is the empty one before the leading slash.
	segs = append(segs[:1], slices.DeleteFunc(segs[1:], func(s string) bool { return s == "" || s == "." })...)
	base := strings.Split(f.linkBase, "/")
	if len(segs) < len(base) || !slices.Equal(segs[:len(base)], base) {
		return nil, fmt.Errorf("%w: the link leads outside the data folder", ErrInvalidPath)
	}
	return segs[len(base):], nil
}

// LinksToDir reports whether the symlink at rel leads to a directory in the tree.
func (f *FS) LinksToDir(rel string) bool {
	real, err := f.Resolve(rel)
	if err != nil {
		return false
	}
	fi, err := f.root.Lstat(real)
	return err == nil && fi.IsDir()
}

// Root exposes the underlying os.Root.
//
// It BYPASSES the state-dir exclusion, so a caller holding it can reach the
// trash and the upload staging area. Two kinds of caller may use it:
//
//   - Read-side packages (internal/listing, internal/thumb) that have already
//     resolved their path through Clean and just need the handle.
//   - internal/trash and internal/upload, which operate INSIDE the state dir by
//     definition — Clean would refuse every one of their paths. They build
//     their paths from StateRel and must never accept one from a request.
//
// Anything else wanting raw access is a bug: route it through Clean.
func (f *FS) Root() *os.Root { return f.root }

// StateRel is the state directory as a root-relative path, e.g.
// "AppData/files". The trash and upload packages build their paths from it.
func (f *FS) StateRel() string { return f.stateRel }

// Open opens a file or directory for reading, following symlinks (see Resolve).
//
// Anything else is refused. O_NONBLOCK because opening a named pipe otherwise
// blocks until a writer appears, which may be never, and no request context can
// interrupt it; it changes nothing for a file.
func (f *FS) Open(virtual string) (*os.File, error) {
	rel, err := f.Clean(virtual)
	if err != nil {
		return nil, err
	}
	if rel, err = f.Resolve(rel); err != nil {
		return nil, err
	}
	h, err := f.root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENXIO) {
		return nil, ErrNotRegular // a socket
	}
	if err != nil {
		return nil, err
	}
	fi, err := h.Stat()
	if err != nil {
		_ = h.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() && !fi.IsDir() {
		_ = h.Close()
		return nil, ErrNotRegular
	}
	return h, nil
}

// Lstat reports on the link itself, which is what a listing wants: a symlink
// should be shown as a symlink rather than silently rendered as its target.
func (f *FS) Lstat(virtual string) (fs.FileInfo, error) {
	rel, err := f.Clean(virtual)
	if err != nil {
		return nil, err
	}
	return f.root.Lstat(rel)
}

// Mkdir creates one directory.
func (f *FS) Mkdir(virtual string, perm os.FileMode) error {
	rel, err := f.Clean(virtual)
	if err != nil {
		return err
	}
	return f.root.Mkdir(rel, perm)
}

// IsCrossDevice reports whether err is the kernel refusing a rename across
// filesystems.
//
// On today's PCS boxes /DATA is a plain directory on the root volume, not a
// mountpoint, so this never fires — verified on holyhorse and wisera. That is an
// observation about the current layout, not a guarantee: a future PCS that puts
// /DATA on its own volume would make every delete-to-trash fail. Callers that
// must survive that fall back to copy-then-delete.
func IsCrossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }
