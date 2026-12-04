package events

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/anemos-labs/sleipnir/internal/core"
)

// Blobs is a content-addressed store for payloads too large or too repetitive
// to inline in the event log: full tool outputs, rendered layers, request
// bodies, images. Identical content is stored once, which is what makes
// logging 50 agents that share a pinned prefix affordable.
type Blobs interface {
	Put(data []byte) (core.Hash, error)
	Get(h core.Hash) ([]byte, error)
	// GetMax is Get that refuses a blob larger than max bytes (ErrBlobTooLarge), before reading it where the store can
	// tell its size first. A reader whose input may have been swapped for a far larger file uses it to bound its memory.
	GetMax(h core.Hash, max int64) ([]byte, error)
	Has(h core.Hash) bool
}

var (
	// ErrBlobNotFound is returned by Get for unknown hashes.
	ErrBlobNotFound = errors.New("blob not found")
	// ErrBlobCorrupt is returned by Get when what is stored under a hash does not
	// hash to it (a torn write, bit rot, or someone rewriting the file), or is not
	// a regular file. The bytes are never returned.
	ErrBlobCorrupt = errors.New("blob is corrupt")
	// ErrInvalidHash is returned for a hash that is not 64 lowercase hex digits:
	// such a string is never turned into a path.
	ErrInvalidHash = errors.New("invalid blob hash")
	// ErrBlobTooLarge is returned by GetMax for a blob over the caller's limit; the
	// content was not read into memory.
	ErrBlobTooLarge = errors.New("blob exceeds the size limit")
)

// ValidHash reports whether h has the form core.HashBytes produces: 64 lowercase
// hex digits. DirBlobs builds file paths from hashes, so anything else (a "..",
// a slash, a NUL) must never get that far; code that reads hashes from files it
// does not control (a checkpoint manifest) can use it to vet them.
func ValidHash(h core.Hash) bool {
	if len(h) != 64 {
		return false
	}
	for i := 0; i < len(h); i++ {
		if c := h[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// DirBlobs stores blobs on disk under dir/ab/cd/<hash>. Directories it creates
// are private to the user (0700, files 0600), a blob is only ever handed out
// after its content has been re-hashed, and only well-formed hashes are
// accepted, so neither a corrupted store nor a hostile hash string can serve the
// wrong bytes or reach a file outside it.
type DirBlobs struct {
	dir string

	mu       sync.Mutex
	verified map[core.Hash]struct{} // blobs Put has already checked on disk, so repeated Puts stay cheap
}

// maxVerified bounds the verified set; it is simply cleared when full.
const maxVerified = 4096

// NewDirBlobs opens (creating if needed) a blob directory.
func NewDirBlobs(dir string) (*DirBlobs, error) {
	if err := makePrivateDir(dir); err != nil {
		return nil, err
	}
	return &DirBlobs{dir: dir, verified: map[core.Hash]struct{}{}}, nil
}

// makePrivateDir creates dir (and any missing parents) readable by the owner
// only. A directory that already exists keeps its mode: it may be somewhere the
// caller chose on purpose, and the files in it are private regardless.
func makePrivateDir(dir string) error { return os.MkdirAll(dir, 0o700) }

// path returns where blob h lives. h must be valid (see ValidHash).
func (d *DirBlobs) path(h core.Hash) string {
	s := string(h)
	if len(s) < 5 {
		return filepath.Join(d.dir, "_", s)
	}
	return filepath.Join(d.dir, s[:2], s[2:4], s)
}

// Put stores data and returns its hash. Writes are atomic (temp file +
// rename), so concurrent Puts of the same content are safe. A file that is
// already there under the hash is trusted only if it really holds data: a
// short, torn or rewritten file is replaced.
func (d *DirBlobs) Put(data []byte) (core.Hash, error) { return d.put(data, false) }

// PutDurable is Put that returns only once the blob is on the disk: its data and its name are synced, so a power loss right after
// cannot leave an empty file under the hash. It is for what a later run cannot do without (a resume's snapshot); every other blob
// is left to the system's own writeback.
func (d *DirBlobs) PutDurable(data []byte) (core.Hash, error) { return d.put(data, true) }

// put stores data, synced to the disk when durable is set.
func (d *DirBlobs) put(data []byte, durable bool) (core.Hash, error) {
	h := core.HashBytes(data)
	p := d.path(h)
	if d.intact(p, h, len(data)) {
		if durable { // there already, perhaps written by a Put whose data never reached the disk
			if err := syncFile(p); err != nil {
				return "", err
			}
			syncDir(filepath.Dir(p))
		}
		return h, nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".put-*") // 0600
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if durable {
		if err := tmp.Sync(); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return "", err
		}
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if durable {
		syncDir(filepath.Dir(p))
	}
	d.markVerified(h)
	return h, nil
}

// syncFile flushes a file's data to the disk.
func syncFile(p string) error {
	// Windows flushes only a file opened for writing (a read-only handle is "access is denied"); a file that may not be opened
	// so elsewhere is synced through a read-only handle, which those systems allow
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		if f, err = os.Open(p); err != nil {
			return err
		}
	}
	defer f.Close()
	return f.Sync()
}

// syncDir flushes a directory's entries (a rename into it) to the disk, where the system allows it; Windows does not sync a
// directory, and its renames are durable with the file.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return // a directory cannot be opened for syncing there (access is denied); NTFS journals the rename itself
	}
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		f.Close()
	}
}

// intact reports whether p is a regular file holding exactly the size bytes that
// hash to h. The (cheap) size check runs every time; the content is hashed once
// per process and hash.
func (d *DirBlobs) intact(p string, h core.Hash, size int) bool {
	fi, err := os.Lstat(p) // a symlink is not a blob
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != int64(size) {
		return false
	}
	d.mu.Lock()
	_, ok := d.verified[h]
	d.mu.Unlock()
	if ok {
		return true
	}
	b, err := readBlobFile(p, int64(size))
	if err != nil || core.HashBytes(b) != h {
		return false
	}
	d.markVerified(h)
	return true
}

// Remove deletes blob h. A blob that is not there is no error. Callers remove only what nothing else refers to: the store is
// content-addressed, so the same bytes stored for another reason share the file.
func (d *DirBlobs) Remove(h core.Hash) error {
	if !ValidHash(h) {
		return fmt.Errorf("%w: %.64q", ErrInvalidHash, string(h))
	}
	d.forget(h)
	if err := os.Remove(d.path(h)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// forget invalidates the cached verification result for a blob hash under the store lock.
func (d *DirBlobs) forget(h core.Hash) {
	d.mu.Lock()
	delete(d.verified, h)
	d.mu.Unlock()
}

// markVerified caches a blob verification result under lock, clearing the verification cache when
// its capacity is reached.
func (d *DirBlobs) markVerified(h core.Hash) {
	d.mu.Lock()
	if len(d.verified) >= maxVerified {
		clear(d.verified)
	}
	d.verified[h] = struct{}{}
	d.mu.Unlock()
}

// Get reads a blob. The content is hashed before it is returned: if it does not
// hash to h the error wraps ErrBlobCorrupt and no bytes are returned.
func (d *DirBlobs) Get(h core.Hash) ([]byte, error) { return d.GetMax(h, math.MaxInt64) }

// GetMax is Get for callers that must bound their memory: a blob larger than max
// bytes is refused (ErrBlobTooLarge) before it is read.
func (d *DirBlobs) GetMax(h core.Hash, max int64) ([]byte, error) {
	if !ValidHash(h) {
		return nil, fmt.Errorf("%w: %.64q", ErrInvalidHash, string(h))
	}
	b, err := readBlobFile(d.path(h), max)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrBlobNotFound, h.Short())
	}
	if err != nil {
		d.forget(h)
		return nil, fmt.Errorf("blob %s: %w", h.Short(), err)
	}
	if got := core.HashBytes(b); got != h {
		d.forget(h) // Put must look at the file again rather than trust an earlier check
		return nil, &corruptError{read: int64(len(b)), msg: fmt.Sprintf("%s: %s holds %d bytes that hash to %s", ErrBlobCorrupt, h.Short(), len(b), got.Short())}
	}
	return b, nil
}

// corruptError is the ErrBlobCorrupt of a blob that was read in full and hashed wrong: it keeps how much was read (ReadBytes).
type corruptError struct {
	read int64
	msg  string
}

func (e *corruptError) Error() string { return e.msg }
func (e *corruptError) Unwrap() error { return ErrBlobCorrupt }

// ReadBytes reports how many bytes the read that failed with err took in before it failed: the size of a corrupt blob that
// was read and hashed, 0 for any other error. A caller with a byte budget charges it, so failing reads are not free.
func ReadBytes(err error) int64 {
	var c *corruptError
	if errors.As(err, &c) {
		return c.read
	}
	return 0
}

// readBlobFile reads a regular file of at most max bytes without following a
// symlink at the end of the path and without blocking on a FIFO someone planted
// in its place.
func readBlobFile(p string, max int64) ([]byte, error) {
	f, err := os.OpenFile(p, openReadFlags, 0)
	if err != nil {
		if isSymlinkRefusal(err) {
			return nil, fmt.Errorf("%w: not a regular file", ErrBlobCorrupt)
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file", ErrBlobCorrupt)
	}
	if fi.Size() > max {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", ErrBlobTooLarge, fi.Size(), max)
	}
	lim := max // read one byte more than allowed: the file may have grown since the stat
	if lim < math.MaxInt64 {
		lim++
	}
	b, err := io.ReadAll(io.LimitReader(f, lim))
	if err == nil && int64(len(b)) > max {
		return nil, fmt.Errorf("%w: over %d bytes", ErrBlobTooLarge, max)
	}
	return b, err
}

// Has reports whether a blob exists (as a regular file; its content is not
// checked, Get does that).
func (d *DirBlobs) Has(h core.Hash) bool {
	if !ValidHash(h) {
		return false
	}
	fi, err := os.Lstat(d.path(h))
	return err == nil && fi.Mode().IsRegular()
}

// MemBlobs is an in-memory Blobs for tests and ephemeral sessions.
type MemBlobs struct {
	mu sync.RWMutex
	m  map[core.Hash][]byte
}

// NewMemBlobs returns an empty in-memory store.
func NewMemBlobs() *MemBlobs { return &MemBlobs{m: map[core.Hash][]byte{}} }

// Put implements Blobs.
func (m *MemBlobs) Put(data []byte) (core.Hash, error) {
	h := core.HashBytes(data)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.m[h]; !ok {
		m.m[h] = append([]byte(nil), data...)
	}
	return h, nil
}

// Get implements Blobs.
func (m *MemBlobs) Get(h core.Hash) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.m[h]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrBlobNotFound, h.Short())
	}
	return append([]byte(nil), b...), nil
}

// GetMax is Get with a size limit, like DirBlobs.GetMax.
func (m *MemBlobs) GetMax(h core.Hash, max int64) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.m[h]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrBlobNotFound, h.Short())
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", ErrBlobTooLarge, len(b), max)
	}
	return append([]byte(nil), b...), nil
}

// Remove deletes blob h, as DirBlobs.Remove does.
func (m *MemBlobs) Remove(h core.Hash) error {
	m.mu.Lock()
	delete(m.m, h)
	m.mu.Unlock()
	return nil
}

// Has implements Blobs.
func (m *MemBlobs) Has(h core.Hash) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.m[h]
	return ok
}

// All returns a copy of every stored blob, for tests and for dumping an
// in-memory session to disk.
func (m *MemBlobs) All() map[core.Hash][]byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[core.Hash][]byte, len(m.m))
	for h, b := range m.m {
		out[h] = append([]byte(nil), b...)
	}
	return out
}

// Len reports how many distinct blobs are stored.
func (m *MemBlobs) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.m)
}
