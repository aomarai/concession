package ratelimit

import (
	"sync"
	"time"
)

// failureWindow counts the failures recorded for one key inside a window.
type failureWindow struct {
	count int
	first time.Time
}

// Lockout counts failed attempts per key — sign-in brute-force protection —
// and locks the key once the count reaches the limit. The lock lasts until
// the window since the first failure has passed, and a success resets the
// key. Unlike Limiter it records failures only. Callers should key it by the
// raw identifier as typed (normalised), never by a resolved account, so a
// lockout cannot be probed to discover which accounts exist. State is per
// process like every other limiter here. A nil Lockout allows everything,
// which is how a limit is switched off.
type Lockout struct {
	mu        sync.Mutex
	limit     int
	window    time.Duration
	now       func() time.Time
	failures  map[string]*failureWindow
	lastSweep time.Time
	maxKeys   int
}

// NewLockout returns a lockout that locks a key after `limit` failures
// within `window`, or nil (no lockout) when limit or window is not positive.
func NewLockout(limit int, window time.Duration) *Lockout {
	if limit <= 0 || window <= 0 {
		return nil
	}
	return &Lockout{
		limit:    limit,
		window:   window,
		now:      time.Now,
		failures: map[string]*failureWindow{},
		maxKeys:  maxTrackedKeys,
	}
}

// Locked reports whether key is currently locked out and, if so, for how
// long. A lockout whose window has passed is not reported; the entry is
// dropped by the next sweep or restarted by the next Failure.
func (l *Lockout) Locked(key string) (bool, time.Duration) {
	if l == nil {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)

	fw, ok := l.failures[key]
	if !ok || fw.count < l.limit {
		return false, 0
	}
	until := fw.first.Add(l.window).Sub(now)
	if until > 0 {
		return true, until
	}
	return false, 0
}

// Failure records one failed attempt for key. Past the tracking cap the key
// is not remembered, like Limiter (see maxTrackedKeys).
func (l *Lockout) Failure(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)

	fw, ok := l.failures[key]
	if !ok {
		if len(l.failures) >= l.maxKeys {
			return // at the cap: do not remember this key (see maxTrackedKeys)
		}
		fw = &failureWindow{first: now}
		l.failures[key] = fw
	}
	if now.Sub(fw.first) >= l.window {
		// The window since the recorded failures has passed: start over.
		fw.count = 0
		fw.first = now
	}
	fw.count++
}

// Reset forgets a key after a successful attempt.
func (l *Lockout) Reset(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}

// sweep drops entries whose window has fully passed: they lock nothing any
// more, so forgetting them changes nothing.
func (l *Lockout) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < sweepEvery {
		return
	}
	l.lastSweep = now
	for k, fw := range l.failures {
		if now.Sub(fw.first) >= l.window {
			delete(l.failures, k)
		}
	}
}

func (l *Lockout) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.failures)
}
