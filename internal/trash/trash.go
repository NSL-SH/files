// Package trash implements delete-to-trash, restore and purge.
//
// Layout, under ${STATE_DIR}/trash:
//
//	<id>/meta.json          where it came from, how big it was, when
//	<id>/payload/<name>     the file or directory itself, original name kept
//
// Per-item metadata rather than one index file: two concurrent deletes never
// contend on the same file, and a corrupted meta.json costs exactly one item's
// restore path instead of the whole trash. Keeping the original basename inside
// payload/ means the trash is still legible with `ls` when something goes wrong.
//
// Deleting is a rename, so it is instant regardless of size. That is only true
// because the state dir lives inside the data root (see config.StateDirInsideRoot)
// and a PCS has a single filesystem; fsop.Move carries the EXDEV fallback for
// a server with more than one disk, where it is a copy that can take hours.
package trash

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yundera/files/internal/config"
	"github.com/yundera/files/internal/fsop"
	"github.com/yundera/files/internal/ownership"
	"github.com/yundera/files/internal/vfs"
)

// ErrBusy is returned for an item, or a path, that a delete or a restore is still
// moving.
var ErrBusy = errors.New("still being moved to or from the trash, try again once that is done")

// Item is one trashed thing.
type Item struct {
	ID string `json:"id"`
	// OriginalPath is the virtual path it came from, which is where Restore
	// puts it back.
	OriginalPath string    `json:"originalPath"`
	Name         string    `json:"name"`
	IsDir        bool      `json:"isDir"`
	Size         int64     `json:"size"`
	Count        int       `json:"count"`
	DeletedAt    time.Time `json:"deletedAt"`
}

// Store owns the trash directory.
type Store struct {
	fs    *vfs.FS
	cfg   config.Config
	owner ownership.Owner

	// mu guards busy and serialises directory-level operations (purge, empty). It
	// is NOT held while a payload moves, because between two disks that is a copy
	// of any size: the entry is marked busy instead. Nor is it held when OnChange
	// fires, because that lists the trash.
	mu sync.Mutex

	// busy maps the id of each entry whose payload is moving to the real path, in
	// the user's tree, that it comes from or goes to. Such an entry must not be
	// purged, and no other delete or restore may touch that path.
	busy map[string]string

	// move is fsop.Move, except in tests.
	move func(root *os.Root, srcRel, destRel string, o ownership.Owner, prog fsop.Progress) error

	// OnChange fires after anything in the trash changes, so the server can
	// broadcast. Nil is tolerated.
	OnChange func()
}

func New(f *vfs.FS, cfg config.Config) *Store {
	return &Store{fs: f, cfg: cfg, owner: ownership.FromConfig(cfg), busy: map[string]string{}, move: fsop.Move}
}

// rel returns a path inside the trash, relative to the data root.
func (s *Store) rel(parts ...string) string {
	return path.Join(append([]string{s.fs.StateRel(), "trash"}, parts...)...)
}

func (s *Store) changed() {
	if s.OnChange != nil {
		s.OnChange()
	}
}

// realPath follows the links in the folder part of rel, so that one file reached
// by two paths has one name. The last segment is not followed: a link is itself
// what is deleted or restored.
func (s *Store) realPath(rel string) (string, error) {
	parent, err := s.fs.Resolve(path.Dir(rel))
	if err != nil {
		return "", err
	}
	return path.Join(parent, path.Base(rel)), nil
}

// claim marks entry id busy with the real path real. It fails when another entry
// is busy with that path, a folder above it or something inside it. mu must be
// held.
func (s *Store) claim(id, real string) error {
	for _, p := range s.busy {
		if p == real || strings.HasPrefix(p, real+"/") || strings.HasPrefix(real, p+"/") {
			return fmt.Errorf("/%s: %w", p, ErrBusy)
		}
	}
	s.busy[id] = real
	return nil
}

// release ends a claim. Only the holder may call it, and only once: after record
// has ended the claim of a Put, a Restore may already hold a new one for that id.
func (s *Store) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.busy, id)
}

func (s *Store) isBusy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, busy := s.busy[id]
	return busy
}

// idTime is the layout of the timestamp that starts every id.
const idTime = "20060102T150405Z"

// newID returns a time-ordered, filesystem-safe id.
//
// The timestamp prefix means a lexical sort of the directory is a chronological
// sort, which is what the purge needs to find the oldest items without reading
// every meta.json. The random suffix keeps two deletes in the same second apart.
func newID(now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return now.UTC().Format(idTime) + "-" + hex.EncodeToString(b[:])
}

// Put moves a virtual path into the trash. prog is called while the payload is
// copied from another disk, and can cancel that; it may be nil.
func (s *Store) Put(virtual string, prog fsop.Progress) (Item, error) {
	srcRel, err := s.fs.Clean(virtual)
	if err != nil {
		return Item{}, err
	}
	if srcRel == "." {
		return Item{}, errors.New("the data root itself cannot be deleted")
	}
	if err := s.fs.Protected(srcRel); err != nil {
		return Item{}, err
	}
	root := s.fs.Root()
	fi, err := root.Lstat(srcRel)
	if err != nil {
		return Item{}, err
	}
	real, err := s.realPath(srcRel)
	if err != nil {
		return Item{}, err
	}

	// Size is measured before the move. For a directory this is a walk, which
	// makes an O(1) rename into an O(n) operation — accepted, because without it
	// the Trash view cannot tell the user how much disk it is holding, and a
	// walk is still orders of magnitude cheaper than a copy.
	size, count := fsop.TreeSize(root, srcRel)

	item := Item{
		ID:           newID(time.Now()),
		OriginalPath: "/" + srcRel,
		Name:         path.Base(srcRel),
		IsDir:        fi.IsDir(),
		Size:         size,
		Count:        count,
		DeletedAt:    time.Now().UTC(),
	}

	s.mu.Lock()
	err = s.claim(item.ID, real)
	s.mu.Unlock()
	if err != nil {
		return Item{}, err
	}
	// From here record ends the claim on success, and each failure releases it.

	payloadDir := s.rel(item.ID, "payload")
	if err := root.MkdirAll(payloadDir, s.owner.DirMode); err != nil {
		s.release(item.ID)
		return Item{}, fmt.Errorf("prepare trash entry: %w", err)
	}
	err = s.move(root, srcRel, path.Join(payloadDir, item.Name), s.owner, prog)
	if errors.Is(err, fsop.ErrSourceNotRemoved) {
		return Item{}, s.keepCopy(item, err)
	}
	if err != nil {
		// The source is intact, so the entry holds nothing worth keeping.
		_ = root.RemoveAll(s.rel(item.ID))
		s.release(item.ID)
		return Item{}, err
	}
	if err := s.record(item); err != nil {
		// The payload moved but the metadata did not. Put it back rather than
		// leave an item that can never be restored because nothing records
		// where it came from.
		err = errors.Join(fmt.Errorf("record trash entry: %w", err), s.rollback(item, srcRel))
		s.release(item.ID)
		return Item{}, err
	}
	s.changed()
	return item, nil
}

// record writes the metadata of a complete entry, which makes it visible, and in
// the same step ends its busy state, so that whoever sees it can restore it. On
// error the entry stays busy.
func (s *Store) record(item Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writeMeta(item); err != nil {
		return err
	}
	delete(s.busy, item.ID)
	return nil
}

// keepCopy records an entry whose payload is complete but whose source was only
// partly removed. The payload may be the only complete copy, so it becomes a
// normal, restorable item, and the returned error still reports the failure.
func (s *Store) keepCopy(item Item, moveErr error) error {
	err := fmt.Errorf("delete %s (a full copy is in the trash, in %s): %w",
		item.OriginalPath, "/"+s.rel(item.ID, "payload", item.Name), moveErr)
	if metaErr := s.record(item); metaErr != nil {
		s.release(item.ID)
		return errors.Join(err, fmt.Errorf("record trash entry: %w", metaErr))
	}
	s.changed()
	return err
}

// rollback moves a payload back to srcRel and drops its trash entry.
//
// If the move fails the entry is kept: it may hold the only copy of the data.
func (s *Store) rollback(item Item, srcRel string) error {
	root := s.fs.Root()
	payload := s.rel(item.ID, "payload", item.Name)
	if err := s.move(root, payload, srcRel, s.owner, nil); err != nil {
		return fmt.Errorf("put %s back (data kept in %s): %w", item.OriginalPath, "/"+payload, err)
	}
	// The data is back in place; a leftover empty entry is harmless.
	_ = root.RemoveAll(s.rel(item.ID))
	return nil
}

func (s *Store) writeMeta(item Item) error {
	b, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return err
	}
	root := s.fs.Root()
	// Write to a temp name in the same directory and rename, so a crash mid-write
	// cannot leave a half-parsed meta.json.
	tmp := s.rel(item.ID, "meta.json.partial")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, s.owner.FileMode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	s.owner.ApplyFile(f)
	if err := f.Close(); err != nil {
		return err
	}
	return root.Rename(tmp, s.rel(item.ID, "meta.json"))
}

func (s *Store) readMeta(id string) (Item, error) {
	b, err := s.fs.Root().ReadFile(s.rel(id, "meta.json"))
	if err != nil {
		return Item{}, err
	}
	var item Item
	if err := json.Unmarshal(b, &item); err != nil {
		return Item{}, err
	}
	if item.ID == "" {
		item.ID = id
	}
	return item, nil
}

// names returns the raw contents of the trash directory, unsorted.
func (s *Store) names() ([]string, error) {
	dir, err := s.fs.Root().Open(s.rel())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // nothing has been deleted yet
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.Readdirnames(-1)
}

// List returns the trash, newest first.
func (s *Store) List() ([]Item, error) {
	names, err := s.names()
	if err != nil || names == nil {
		return nil, err
	}

	items := make([]Item, 0, len(names))
	for _, id := range names {
		item, err := s.readMeta(id)
		if err != nil {
			if s.isBusy(id) {
				continue // its payload is still arriving
			}
			// A corrupt or half-written entry must not hide the rest of the
			// trash. Skip it; Purge clears it once it is past retention.
			log.Printf("trash: skipping unreadable entry %q: %v", id, err)
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].DeletedAt.After(items[j].DeletedAt) })
	return items, nil
}

// Restore puts an item back where it came from.
func (s *Store) Restore(id string, policy fsop.Policy) (string, error) {
	// The id comes from the client and is joined onto a path that bypasses
	// Clean, exactly as in Delete.
	if !validID(id) {
		return "", fmt.Errorf("invalid trash id")
	}
	payload, finalRel, err := s.beginRestore(id, policy)
	if err != nil {
		return "", err
	}
	err = s.move(s.fs.Root(), payload, finalRel, s.owner, nil)
	if err == nil {
		err = s.fs.Root().RemoveAll(s.rel(id))
	}
	s.release(id)
	if err != nil {
		return "", err
	}
	s.changed()
	return "/" + finalRel, nil
}

// beginRestore picks where item id goes and marks it busy. The caller moves
// payload to finalRel and then releases id.
func (s *Store) beginRestore(id string, policy fsop.Policy) (payload, finalRel string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, busy := s.busy[id]; busy {
		return "", "", ErrBusy
	}
	item, err := s.readMeta(id)
	if err != nil {
		return "", "", fmt.Errorf("no such trash item")
	}
	// The name is joined onto the payload path, which also bypasses Clean. Put
	// always records a single path segment, so anything else is not ours.
	if item.Name == "" || item.Name == "." || item.Name == ".." || strings.ContainsAny(item.Name, `/\`) {
		return "", "", fmt.Errorf("no such trash item")
	}
	// The recorded path came from a Clean at delete time, but it has been on
	// disk since — re-validate rather than trust it.
	destRel, err := s.fs.Clean(item.OriginalPath)
	if err != nil {
		return "", "", err
	}
	root := s.fs.Root()

	// The original parent may have been deleted in the meantime. Recreate it
	// with the configured ownership rather than failing the restore.
	if parent := path.Dir(destRel); parent != "." && parent != "/" {
		if err := fsop.MkdirAll(root, parent, s.owner); err != nil {
			return "", "", err
		}
	}
	finalRel, err = fsop.Resolve(root, destRel, policy)
	if err != nil {
		return "", "", err
	}
	real, err := s.realPath(finalRel)
	if err != nil {
		return "", "", err
	}
	if err := s.claim(id, real); err != nil {
		return "", "", err
	}
	return s.rel(id, "payload", item.Name), finalRel, nil
}

// Delete removes items permanently. Busy items are left alone and reported as
// ErrBusy, after the others are gone.
func (s *Store) Delete(ids []string) error {
	removed, err := s.remove(ids)
	if err != nil {
		return err
	}
	if removed < len(ids) {
		return ErrBusy
	}
	return nil
}

// remove deletes the entries that are not busy and returns how many that were.
func (s *Store) remove(ids []string) (removed int, err error) {
	if removed, err = s.removeLocked(ids); err != nil {
		return removed, err
	}
	s.changed()
	return removed, nil
}

func (s *Store) removeLocked(ids []string) (removed int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if !validID(id) {
			return removed, fmt.Errorf("invalid trash id")
		}
		if _, busy := s.busy[id]; busy {
			continue
		}
		if err := s.fs.Root().RemoveAll(s.rel(id)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Empty removes everything except the entries that are busy.
func (s *Store) Empty() error {
	if err := s.emptyLocked(); err != nil {
		return err
	}
	s.changed()
	return nil
}

func (s *Store) emptyLocked() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.fs.Root()
	names, err := s.names()
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, busy := s.busy[name]; busy {
			continue
		}
		if err := root.RemoveAll(s.rel(name)); err != nil {
			return err
		}
	}
	return root.MkdirAll(s.rel(), s.owner.DirMode)
}

// validID rejects anything that is not a name this package generated.
//
// Ids arrive from the client, and every one of them is joined onto a path. The
// vfs would catch a traversal anyway, but the trash builds its paths from
// StateRel and so goes around Clean — this is the check that stands in for it.
func validID(id string) bool {
	if id == "" || len(id) > 64 || strings.ContainsAny(id, "/\\.") {
		return false
	}
	for _, r := range id {
		ok := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-'
		if !ok {
			return false
		}
	}
	return true
}

// expiredOrphans returns the ids of entries that List cannot show, because
// their metadata is missing or corrupt, and that were deleted before cutoff.
//
// It skips busy entries, so that a Put which has not yet written meta.json is not
// mistaken for one. An orphan stays an orphan once mu is released: only Put writes
// metadata, and only for an id it has just created.
func (s *Store) expiredOrphans(cutoff time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	names, err := s.names()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, id := range names {
		if !validID(id) {
			continue // not something this package created
		}
		if _, busy := s.busy[id]; busy {
			continue
		}
		if _, err := s.readMeta(id); err == nil {
			continue
		}
		fi, err := s.fs.Root().Lstat(s.rel(id))
		if err != nil || !fi.IsDir() {
			continue
		}
		prefix, _, _ := strings.Cut(id, "-")
		deletedAt, err := time.Parse(idTime, prefix)
		if err != nil {
			deletedAt = fi.ModTime()
		}
		if deletedAt.Before(cutoff) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Purge enforces the retention period and the size cap. Oldest first.
func (s *Store) Purge() (removed int, err error) {
	items, err := s.List()
	if err != nil {
		return 0, err
	}
	// Oldest first, which is both the retention order and the eviction order.
	sort.Slice(items, func(i, j int) bool { return items[i].DeletedAt.Before(items[j].DeletedAt) })

	var total int64
	for _, it := range items {
		total += it.Size
	}

	var doomed []string
	cutoff := time.Now().Add(-s.cfg.TrashRetention)
	keep := items[:0:0]
	for _, it := range items {
		if s.cfg.TrashRetention > 0 && it.DeletedAt.Before(cutoff) {
			doomed = append(doomed, it.ID)
			total -= it.Size
			continue
		}
		keep = append(keep, it)
	}
	if s.cfg.TrashMaxBytes > 0 {
		for _, it := range keep {
			if total <= s.cfg.TrashMaxBytes {
				break
			}
			doomed = append(doomed, it.ID)
			total -= it.Size
		}
	}
	if s.cfg.TrashRetention > 0 {
		// Last, because remove stops at the first failure and an orphan may be
		// the remains of a delete that already failed once.
		orphans, err := s.expiredOrphans(cutoff)
		if err != nil {
			return 0, err
		}
		doomed = append(doomed, orphans...)
	}
	if len(doomed) == 0 {
		return 0, nil
	}
	removed, err = s.remove(doomed)
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// RunPurgeLoop purges at startup and daily thereafter.
func (s *Store) RunPurgeLoop() {
	purge := func() {
		if n, err := s.Purge(); err != nil {
			// Not fatal: a trash that cannot be purged is a disk-space problem,
			// not a reason to stop serving files.
			log.Printf("trash: purge failed: %v", err)
		} else if n > 0 {
			log.Printf("trash: purged %d expired item(s)", n)
		}
	}
	purge()
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for range t.C {
			purge()
		}
	}()
}
