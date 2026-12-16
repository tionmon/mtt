package fsutil

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"
)

// FileMeta holds cross-platform low-level file attributes.
type FileMeta struct {
	Size          int64
	ModTime       time.Time
	HardlinkCount uint64
	DeviceID      string
}

// NormalizeNFC converts paths or names to Unicode NFC form to avoid
// macOS / FUSE NFD mismatches during search and deduplication.
func NormalizeNFC(s string) string {
	return norm.NFC.String(s)
}

// NormalizePathKey returns a canonical normalized path key for maps/locks.
func NormalizePathKey(p string) string {
	clean := filepath.Clean(NormalizeNFC(p))
	return clean
}

// EnsureAllowedPath verifies target lies inside at least one allowed root.
// If allowedRoots is empty, all absolute paths are permitted.
func EnsureAllowedPath(target string, allowedRoots []string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", errors.New("path is empty")
	}
	absTarget, err := filepath.Abs(filepath.Clean(target))
	if err != nil {
		return "", err
	}
	if len(allowedRoots) == 0 {
		return absTarget, nil
	}
	// Resolve symlinks on the existing ancestor so traversal links cannot escape.
	resolvedTarget := resolveBestEffort(absTarget)
	for _, root := range allowedRoots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		absRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			continue
		}
		resolvedRoot := resolveBestEffort(absRoot)
		rel, err := filepath.Rel(resolvedRoot, resolvedTarget)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return absTarget, nil
		}
	}
	return "", fmt.Errorf("path %q is outside allowed roots", target)
}

func resolveBestEffort(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	dir := filepath.Dir(p)
	base := filepath.Base(p)
	if dir == p {
		return p
	}
	return filepath.Join(resolveBestEffort(dir), base)
}

// PathLocker provides cross-entrypoint per-file write exclusion so watcher,
// manual scrape, cropper, and subtitle backfill never race on the same path.
type PathLocker struct {
	mu    sync.Mutex
	locks map[string]*refLock
}

type refLock struct {
	mu   sync.Mutex
	refs int
}

func NewPathLocker() *PathLocker {
	return &PathLocker{locks: make(map[string]*refLock)}
}

// Lock acquires an exclusive lock for a normalized file path and returns unlock.
func (pl *PathLocker) Lock(path string) func() {
	key := strings.ToLower(NormalizePathKey(path))
	pl.mu.Lock()
	rl, ok := pl.locks[key]
	if !ok {
		rl = &refLock{}
		pl.locks[key] = rl
	}
	rl.refs++
	pl.mu.Unlock()

	rl.mu.Lock()
	return func() {
		rl.mu.Unlock()
		pl.mu.Lock()
		rl.refs--
		if rl.refs <= 0 {
			delete(pl.locks, key)
		}
		pl.mu.Unlock()
	}
}

// AtomicWriteFile stages data in localTmpDir (never on FUSE mounts), validates
// write completeness, sets 0644 permissions (so Emby can always read covers/NFO),
// and atomically moves or streams it into dstPath.
func AtomicWriteFile(dstPath string, data []byte, localTmpDir string) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	if localTmpDir == "" {
		localTmpDir = os.TempDir()
	}
	if err := os.MkdirAll(localTmpDir, 0o755); err != nil {
		return err
	}

	tmpName := filepath.Join(localTmpDir, "mtt-"+randomHex(8)+".tmp")
	f, err := os.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	n, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(tmpName)
		return writeErr
	}
	if n != len(data) {
		_ = os.Remove(tmpName)
		return io.ErrShortWrite
	}
	if syncErr != nil {
		_ = os.Remove(tmpName)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpName)
		return closeErr
	}
	_ = ApplyReadablePermissions(tmpName)

	// Fast path: same filesystem rename.
	if err := SafeRename(tmpName, dstPath); err == nil {
		_ = ApplyReadablePermissions(dstPath)
		return nil
	}

	// Cross-device fallback: write directly to dstPath and clean local temp file.
	defer os.Remove(tmpName)
	df, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := df.Write(data); err != nil {
		_ = df.Close()
		return err
	}
	if err := df.Sync(); err != nil {
		_ = df.Close()
		return err
	}
	if err := df.Close(); err != nil {
		return err
	}
	_ = ApplyReadablePermissions(dstPath)
	return nil
}

// SafeRename handles FUSE/CD2 transient EBUSY errors with backoff and verifies
// target existence when rename reports a false-negative error.
func SafeRename(src, dst string) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := os.Rename(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
		}
		// FUSE/CD2 false-negative check: if dst now exists and src is gone, succeed.
		_, dstErr := os.Stat(dst)
		_, srcErr := os.Stat(src)
		if dstErr == nil && os.IsNotExist(srcErr) {
			return nil
		}
		if !isRetryableFSError(lastErr) {
			break
		}
		time.Sleep(time.Duration(150*(attempt+1)) * time.Millisecond)
	}
	return lastErr
}

// CopyFile copies src to dst with size verification and explicit readable permissions.
func CopyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	sf, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sf.Close()
	st, err := sf.Stat()
	if err != nil {
		return err
	}

	df, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(df, sf)
	syncErr := df.Sync()
	closeErr := df.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if n != st.Size() {
		_ = os.Remove(dst)
		return fmt.Errorf("copy size mismatch: copied %d, want %d", n, st.Size())
	}
	if syncErr != nil {
		_ = os.Remove(dst)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	_ = ApplyReadablePermissions(dst)
	return nil
}

// MoveFile tries same-device atomic rename first; if cross-device, copies with
// full verification before removing source so source is never lost on error.
func MoveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := SafeRename(src, dst); err == nil {
		return nil
	}
	if err := CopyFile(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

// SameDevice reports whether two paths reside on the same filesystem/volume.
// Non-existent paths fall back to their nearest existing ancestor directory.
func SameDevice(a, b string) (bool, error) {
	ea := nearestExisting(a)
	eb := nearestExisting(b)
	ma, err := StatMeta(ea)
	if err != nil {
		return false, err
	}
	mb, err := StatMeta(eb)
	if err != nil {
		return false, err
	}
	return ma.DeviceID != "" && ma.DeviceID == mb.DeviceID, nil
}

func nearestExisting(p string) string {
	cur := filepath.Clean(p)
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

// SafeRemoveEmptyParents removes empty directories upwards starting from dir,
// strictly stopping before stopRoot or when encountering any non-empty directory.
func SafeRemoveEmptyParents(dir, stopRoot string) {
	if dir == "" || stopRoot == "" {
		return
	}
	cur, err1 := filepath.Abs(filepath.Clean(dir))
	root, err2 := filepath.Abs(filepath.Clean(stopRoot))
	if err1 != nil || err2 != nil {
		return
	}
	for {
		if strings.EqualFold(cur, root) {
			return
		}
		rel, err := filepath.Rel(root, cur)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return
		}
		entries, err := os.ReadDir(cur)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(cur); err != nil {
			return
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return
		}
		cur = parent
	}
}

func isRetryableFSError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "busy") ||
		strings.Contains(msg, "resource temporarily unavailable") ||
		strings.Contains(msg, "used by another process")
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
