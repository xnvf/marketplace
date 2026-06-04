package control

import (
	"sync"
	"sync/atomic"
	"time"
)

// marketplaceIPRateTracker provides in-memory per-IP rate limiting with
// automatic temporary banning for abuse detection.  Each bucket tracks
// request counts within aligned time windows.

type ipRateBucket struct {
	count  atomic.Int64
	window int64
}

type ipBanEntry struct {
	IP        string
	BannedAt  time.Time
	ExpiresAt time.Time
	Reason    string
}

type marketplaceIPRateTracker struct {
	mu           sync.RWMutex
	buckets      map[string]*ipRateBucket
	banned       map[string]ipBanEntry
	maxPerWindow int64
	windowSecs   int64
	banDuration  time.Duration
	autoBan      bool
	cleanupEvery time.Duration
	lastCleanup  time.Time
}

var (
	globalIPRateTracker     *marketplaceIPRateTracker
	globalIPRateTrackerOnce sync.Once
	authRateTracker         *marketplaceIPRateTracker
	authRateTrackerOnce     sync.Once
)

func getGlobalIPRateTracker() *marketplaceIPRateTracker {
	globalIPRateTrackerOnce.Do(func() {
		globalIPRateTracker = newMarketplaceIPRateTracker(300, 60, 30*time.Minute)
	})
	return globalIPRateTracker
}

func getAuthRateTracker() *marketplaceIPRateTracker {
	authRateTrackerOnce.Do(func() {
		authRateTracker = newMarketplaceIPRateTracker(10, 60, 15*time.Minute)
	})
	return authRateTracker
}

func newMarketplaceIPRateTracker(maxPerWindow, windowSecs int64, banDuration time.Duration) *marketplaceIPRateTracker {
	return &marketplaceIPRateTracker{
		buckets:      make(map[string]*ipRateBucket, 1024),
		banned:       make(map[string]ipBanEntry, 32),
		maxPerWindow: maxPerWindow,
		windowSecs:   windowSecs,
		banDuration:  banDuration,
		autoBan:      true,
		cleanupEvery: 5 * time.Minute,
		lastCleanup:  time.Now(),
	}
}

func (t *marketplaceIPRateTracker) AllowAndRecordIP(ip string) (allowed bool, reason string) {
	return t.allowAndRecordIPWithLimit(ip, t.maxPerWindow)
}

func (t *marketplaceIPRateTracker) AllowAndRecordIPWithLimit(ip string, maxPerWindow int64) (allowed bool, reason string) {
	return t.allowAndRecordIPWithLimit(ip, maxPerWindow)
}

func (t *marketplaceIPRateTracker) allowAndRecordIPWithLimit(ip string, maxPerWindow int64) (allowed bool, reason string) {
	if ip == "" {
		return true, ""
	}
	now := time.Now()

	t.mu.RLock()
	if ban, ok := t.banned[ip]; ok {
		if now.Before(ban.ExpiresAt) {
			t.mu.RUnlock()
			return false, "ip banned until " + ban.ExpiresAt.Format(time.RFC3339) + ": " + ban.Reason
		}
	}
	t.mu.RUnlock()

	windowStart := now.Unix() / t.windowSecs * t.windowSecs

	t.mu.Lock()
	defer t.mu.Unlock()

	if now.Sub(t.lastCleanup) > t.cleanupEvery {
		t.cleanupLocked(now)
		t.lastCleanup = now
	}

	bucket, ok := t.buckets[ip]
	if !ok || bucket.window != windowStart {
		bucket = &ipRateBucket{window: windowStart}
		bucket.count.Store(1)
		t.buckets[ip] = bucket
		return true, ""
	}

	c := bucket.count.Add(1)
	if c > maxPerWindow {
		if t.autoBan {
			t.banned[ip] = ipBanEntry{
				IP:        ip,
				BannedAt:  now,
				ExpiresAt: now.Add(t.banDuration),
				Reason:    "exceeded per-IP rate limit (" + ip + ")",
			}
			delete(t.buckets, ip)
		}
		return false, "exceeded per-IP rate limit"
	}
	return true, ""
}

func (t *marketplaceIPRateTracker) IsBanned(ip string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if ban, ok := t.banned[ip]; ok {
		return time.Now().Before(ban.ExpiresAt)
	}
	return false
}

func (t *marketplaceIPRateTracker) BanIP(ip, reason string, duration time.Duration) {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.banned[ip] = ipBanEntry{
		IP:        ip,
		BannedAt:  now,
		ExpiresAt: now.Add(duration),
		Reason:    reason,
	}
}

func (t *marketplaceIPRateTracker) BannedIPs() []ipBanEntry {
	t.mu.RLock()
	defer t.mu.RUnlock()
	now := time.Now()
	out := make([]ipBanEntry, 0, len(t.banned))
	for _, ban := range t.banned {
		if now.Before(ban.ExpiresAt) {
			out = append(out, ban)
		}
	}
	return out
}

func (t *marketplaceIPRateTracker) cleanupLocked(now time.Time) {
	for ip, bucket := range t.buckets {
		if now.Unix()-bucket.window > t.windowSecs*2 {
			delete(t.buckets, ip)
		}
	}
	for ip, ban := range t.banned {
		if now.After(ban.ExpiresAt) {
			delete(t.banned, ip)
		}
	}
}
