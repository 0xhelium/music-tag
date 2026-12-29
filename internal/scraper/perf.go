package scraper

import (
	"fmt"
	"sync"
	"time"

	"github.com/tagflow/music-tag/internal/logger"
)

// sourceBreaker implements a lightweight per-source circuit breaker so unreachable or
// chronically timing-out sources (e.g. overseas APIs without a proxy) stop stalling every track.
type sourceBreaker struct {
	mu           sync.Mutex
	threshold    int
	cooldown     time.Duration
	states       map[string]*breakerEntry
	nowFunc      func() time.Time
}

type breakerEntry struct {
	consecutiveFails int
	openUntil        time.Time
	lastError        string
}

func newSourceBreaker(threshold int, cooldown time.Duration) *sourceBreaker {
	if threshold <= 0 {
		threshold = 3
	}
	if cooldown <= 0 {
		cooldown = 2 * time.Minute
	}
	return &sourceBreaker{
		threshold: threshold,
		cooldown:  cooldown,
		states:    make(map[string]*breakerEntry),
		nowFunc:   time.Now,
	}
}

func (b *sourceBreaker) now() time.Time {
	if b.nowFunc != nil {
		return b.nowFunc()
	}
	return time.Now()
}

// Allow reports whether a source may be queried right now.
// When blocked, it returns the remaining cooldown duration and last error reason.
func (b *sourceBreaker) Allow(sourceKey string) (bool, time.Duration, string) {
	if b == nil || sourceKey == "" {
		return true, 0, ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.states[sourceKey]
	if !ok || st.openUntil.IsZero() {
		return true, 0, ""
	}
	now := b.now()
	if now.Before(st.openUntil) {
		return false, st.openUntil.Sub(now), st.lastError
	}
	// Cooldown expired -> allow a half-open probe
	st.openUntil = time.Time{}
	return true, 0, ""
}

func (b *sourceBreaker) RecordSuccess(sourceKey string) {
	if b == nil || sourceKey == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if st, ok := b.states[sourceKey]; ok {
		st.consecutiveFails = 0
		st.openUntil = time.Time{}
		st.lastError = ""
	}
}

func isBreakerErrorCode(code string) bool {
	switch code {
	case "TIMEOUT", "NETWORK_ERROR", "UPSTREAM_5XX", "RATE_LIMIT":
		return true
	default:
		return false
	}
}

func (b *sourceBreaker) RecordFailure(sourceKey, displayName, errorCode string) {
	if b == nil || sourceKey == "" || !isBreakerErrorCode(errorCode) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.states[sourceKey]
	if !ok {
		st = &breakerEntry{}
		b.states[sourceKey] = st
	}
	st.consecutiveFails++
	st.lastError = errorCode
	if st.consecutiveFails >= b.threshold {
		st.openUntil = b.now().Add(b.cooldown)
		logger.Module("scraper").Warn("数据源连续失败，已触发临时熔断冷却",
			"source", displayName,
			"key", sourceKey,
			"consecutive_fails", st.consecutiveFails,
			"error_code", errorCode,
			"cooldown_sec", int(b.cooldown.Seconds()),
		)
	}
}

func (b *sourceBreaker) Reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.states = make(map[string]*breakerEntry)
}

// coverCacheEntry stores a validated downloaded cover image so tracks from the same album
// reuse the already-fetched cover in <1ms instead of downloading it repeatedly.
type coverCacheEntry struct {
	data      []byte
	width     int
	height    int
	format    string
	info      string
	expiresAt time.Time
}

type coverFlight struct {
	done  chan struct{}
	entry *coverCacheEntry
	err   string
	code  string
}

type coverCache struct {
	mu         sync.Mutex
	entries    map[string]*coverCacheEntry
	order      []string
	inFlight   map[string]*coverFlight
	totalBytes int64
	maxBytes   int64
	maxEntries int
	ttl        time.Duration
}

func newCoverCache(maxEntries int, maxBytes int64, ttl time.Duration) *coverCache {
	if maxEntries <= 0 {
		maxEntries = 256
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 20 // 64 MiB cap
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return &coverCache{
		entries:    make(map[string]*coverCacheEntry),
		inFlight:   make(map[string]*coverFlight),
		maxBytes:   maxBytes,
		maxEntries: maxEntries,
		ttl:        ttl,
	}
}

func (c *coverCache) Get(url string) (*coverCacheEntry, bool) {
	if c == nil || url == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[url]
	if !ok {
		return nil, false
	}
	if time.Now().After(e.expiresAt) {
		c.deleteLocked(url)
		return nil, false
	}
	return e, true
}

func (c *coverCache) Put(url string, entry *coverCacheEntry) {
	if c == nil || url == "" || entry == nil || len(entry.data) == 0 {
		return
	}
	if int64(len(entry.data)) > c.maxBytes/2 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.entries[url]; exists {
		c.deleteLocked(url)
	}
	entry.expiresAt = time.Now().Add(c.ttl)
	c.entries[url] = entry
	c.order = append(c.order, url)
	c.totalBytes += int64(len(entry.data))

	for len(c.entries) > c.maxEntries || c.totalBytes > c.maxBytes {
		if len(c.order) == 0 {
			break
		}
		oldest := c.order[0]
		c.order = c.order[1:]
		c.deleteLocked(oldest)
	}
}

func (c *coverCache) deleteLocked(url string) {
	if old, ok := c.entries[url]; ok {
		c.totalBytes -= int64(len(old.data))
		delete(c.entries, url)
	}
}

// AcquireFlight deduplicates concurrent downloads of the exact same cover URL.
// Returns (nil, flight, true) if caller should perform the download and call FinishFlight;
// returns (entry, nil, false) on immediate cache hit;
// returns (nil, existingFlight, false) if caller should wait on existingFlight.done.
func (c *coverCache) AcquireFlight(url string) (*coverCacheEntry, *coverFlight, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[url]; ok {
		if time.Now().Before(e.expiresAt) {
			return e, nil, false
		}
		c.deleteLocked(url)
	}
	if fl, ok := c.inFlight[url]; ok {
		return nil, fl, false
	}
	fl := &coverFlight{done: make(chan struct{})}
	c.inFlight[url] = fl
	return nil, fl, true
}

func (c *coverCache) FinishFlight(url string, fl *coverFlight, entry *coverCacheEntry, errCode, errMsg string) {
	c.mu.Lock()
	fl.entry = entry
	fl.code = errCode
	fl.err = errMsg
	delete(c.inFlight, url)
	close(fl.done)
	c.mu.Unlock()
	if entry != nil {
		c.Put(url, entry)
	}
}

func formatCachedCoverInfo(e *coverCacheEntry) string {
	if e.info != "" {
		return e.info
	}
	if e.width > 0 && e.height > 0 {
		return fmt.Sprintf("%d×%d %s (%.0f KB)", e.width, e.height, e.format, float64(len(e.data))/1024.0)
	}
	return fmt.Sprintf("%s (%.0f KB)", e.format, float64(len(e.data))/1024.0)
}
