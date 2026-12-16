package metatube

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cacheEntry struct {
	data      []byte
	expiresAt time.Time
}

// ResilienceManager handles domain-scoped caches (positive long TTL, negative short/no TTL),
// disk image caching, and 429 Retry-After backoff windows.
type ResilienceManager struct {
	mu           sync.RWMutex
	mem          map[string]map[string]cacheEntry // domain -> key -> entry
	backoffs     map[string]time.Time             // scope -> until
	imageDiskDir string
}

func NewResilienceManager(cacheRoot string) *ResilienceManager {
	imgDir := filepath.Join(cacheRoot, "images")
	_ = os.MkdirAll(imgDir, 0o755)
	return &ResilienceManager{
		mem: map[string]map[string]cacheEntry{
			"metadata":  {},
			"trailers":  {},
			"subtitles": {},
		},
		backoffs:     map[string]time.Time{},
		imageDiskDir: imgDir,
	}
}

func (rm *ResilienceManager) GetJSON(domain, key string, dst any) bool {
	rm.mu.RLock()
	dom := rm.mem[domain]
	ent, ok := dom[key]
	rm.mu.RUnlock()
	if !ok || time.Now().After(ent.expiresAt) {
		return false
	}
	return json.Unmarshal(ent.data, dst) == nil
}

func (rm *ResilienceManager) SetJSON(domain, key string, val any, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	b, err := json.Marshal(val)
	if err != nil {
		return
	}
	rm.mu.Lock()
	if rm.mem[domain] == nil {
		rm.mem[domain] = map[string]cacheEntry{}
	}
	rm.mem[domain][key] = cacheEntry{
		data:      b,
		expiresAt: time.Now().Add(ttl),
	}
	rm.mu.Unlock()
}

func (rm *ResilienceManager) ImageDiskPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(rm.imageDiskDir, h[:2], h+".bin")
}

func (rm *ResilienceManager) GetImageDisk(key string) ([]byte, bool) {
	p := rm.ImageDiskPath(key)
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return nil, false
	}
	return b, true
}

func (rm *ResilienceManager) SetImageDisk(key string, data []byte) {
	if len(data) == 0 {
		return
	}
	p := rm.ImageDiskPath(key)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, data, 0o644)
}

// CheckBackoff returns remaining wait time if scope is currently rate-limited (429).
func (rm *ResilienceManager) CheckBackoff(scope string) (time.Duration, bool) {
	rm.mu.RLock()
	until, ok := rm.backoffs[scope]
	rm.mu.RUnlock()
	if !ok {
		return 0, false
	}
	rem := time.Until(until)
	if rem <= 0 {
		rm.mu.Lock()
		delete(rm.backoffs, scope)
		rm.mu.Unlock()
		return 0, false
	}
	return rem, true
}

// RecordRetryAfter parses HTTP Retry-After (seconds) and installs a backoff window.
func (rm *ResilienceManager) RecordRetryAfter(scope, retryAfterHeader string, defaultSec int) {
	sec := defaultSec
	if v := strings.TrimSpace(retryAfterHeader); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 3600 {
			sec = n
		}
	}
	if sec <= 0 {
		sec = 15
	}
	until := time.Now().Add(time.Duration(sec) * time.Second)
	rm.mu.Lock()
	if prev, ok := rm.backoffs[scope]; !ok || until.After(prev) {
		rm.backoffs[scope] = until
	}
	rm.mu.Unlock()
}

func (rm *ResilienceManager) ClearDomain(domain string) int64 {
	var count int64
	if domain == "all" || domain == "images" {
		_ = filepath.WalkDir(rm.imageDiskDir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if os.Remove(path) == nil {
					count++
				}
			}
			return nil
		})
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if domain == "all" {
		for k, m := range rm.mem {
			count += int64(len(m))
			rm.mem[k] = map[string]cacheEntry{}
		}
		rm.backoffs = map[string]time.Time{}
		return count
	}
	if m, ok := rm.mem[domain]; ok {
		count += int64(len(m))
		rm.mem[domain] = map[string]cacheEntry{}
	}
	delete(rm.backoffs, domain)
	return count
}

func (rm *ResilienceManager) Stats(translationEntries int64, subtitleEntries int64) []CacheDomainStats {
	rm.mu.RLock()
	defer rm.mu.RUnlock()

	now := time.Now()
	memStats := func(dom string) CacheDomainStats {
		st := CacheDomainStats{Domain: dom}
		for _, e := range rm.mem[dom] {
			if now.Before(e.expiresAt) {
				st.Entries++
				st.Bytes += int64(len(e.data))
			}
		}
		if u, ok := rm.backoffs[dom]; ok && u.After(now) {
			st.BackoffTo = u
		}
		return st
	}

	var imgCount, imgBytes int64
	_ = filepath.WalkDir(rm.imageDiskDir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			imgCount++
			if fi, e := d.Info(); e == nil {
				imgBytes += fi.Size()
			}
		}
		return nil
	})

	subSt := memStats("subtitles")
	subSt.Entries += subtitleEntries

	return []CacheDomainStats{
		memStats("metadata"),
		{Domain: "images", Entries: imgCount, Bytes: imgBytes},
		memStats("trailers"),
		subSt,
		{Domain: "translations", Entries: translationEntries},
	}
}
