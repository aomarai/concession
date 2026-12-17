package ratelimit

import (
	"sync"
	"testing"
	"time"
)

func newLockout(limit int, window time.Duration) (*Lockout, *clock) {
	c := &clock{t: time.Unix(1_000_000, 0)}
	l := NewLockout(limit, window)
	l.now = c.now
	return l, c
}

func TestLockoutNilAllowsEverything(t *testing.T) {
	l := NewLockout(0, time.Hour)
	if ok, retry := l.Locked("a"); ok || retry != 0 {
		t.Errorf("the nil lockout should allow everything, got %v %v", ok, retry)
	}
	l.Failure("a")
	l.Reset("a")
	if l = NewLockout(3, 0); l != nil {
		t.Error("a non-positive window should switch the lockout off")
	}
}

func TestLockoutLocksAfterTheLimit(t *testing.T) {
	l, c := newLockout(3, time.Hour)
	for i := 1; i <= 2; i++ {
		l.Failure("a")
		if ok, _ := l.Locked("a"); ok {
			t.Fatalf("locked after %d failures; the limit is 3", i)
		}
	}
	l.Failure("a")
	ok, retry := l.Locked("a")
	if !ok {
		t.Fatal("the third failure should lock the key")
	}
	if retry <= 0 || retry > time.Hour {
		t.Errorf("the retry hint should be inside the window, got %v", retry)
	}

	// The lock holds as the window drains…
	c.advance(30 * time.Minute)
	if ok, retry := l.Locked("a"); !ok || retry > 30*time.Minute {
		t.Errorf("still locked with at most half an hour left, got %v %v", ok, retry)
	}
	// …and lapses once the window has passed.
	c.advance(31 * time.Minute)
	if ok, _ := l.Locked("a"); ok {
		t.Error("the lockout should lapse once the window has passed")
	}
}

func TestLockoutKeysAreIndependent(t *testing.T) {
	l, _ := newLockout(1, time.Hour)
	l.Failure("a")
	l.Failure("a")
	if ok, _ := l.Locked("a"); !ok {
		t.Fatal("a should be locked")
	}
	if ok, _ := l.Locked("b"); ok {
		t.Error("b should not be locked")
	}
}

func TestLockoutResetClearsTheCount(t *testing.T) {
	l, _ := newLockout(3, time.Hour)
	l.Failure("a")
	l.Failure("a")
	l.Reset("a")
	l.Failure("a")
	l.Failure("a")
	if ok, _ := l.Locked("a"); ok {
		t.Error("two failures after a reset should stay under the limit")
	}
}

func TestLockoutFailureAfterExpiryRestartsTheWindow(t *testing.T) {
	// A window shorter than the sweep interval: the entry survives the
	// sweep, so Failure has to notice the passed window itself.
	l, c := newLockout(2, 30*time.Second)
	l.Failure("a")
	l.Failure("a")
	if ok, _ := l.Locked("a"); !ok {
		t.Fatal("the key should be locked")
	}
	c.advance(31 * time.Second) // past the window, inside the sweep interval
	if ok, _ := l.Locked("a"); ok {
		t.Error("a lapsed lockout should not hold, even unswept")
	}
	l.Failure("a")
	if ok, _ := l.Locked("a"); ok {
		t.Error("the restarted window should count from zero")
	}
	l.Failure("a")
	if ok, _ := l.Locked("a"); !ok {
		t.Error("two failures in the new window should lock again")
	}
}

func TestLockoutSweepsExpiredEntries(t *testing.T) {
	l, c := newLockout(5, time.Minute)
	l.Failure("a")
	l.Failure("a")
	if n := l.size(); n != 1 {
		t.Fatalf("size = %d, want 1", n)
	}
	c.advance(2 * time.Minute) // past the window and the sweep interval
	l.Failure("b")             // triggers the sweep
	if n := l.size(); n != 1 {
		t.Errorf("the expired entry should have been swept, size = %d", n)
	}
}

func TestLockoutStopsTrackingAtTheCap(t *testing.T) {
	l, _ := newLockout(10, time.Hour)
	l.maxKeys = 2
	l.Failure("a")
	l.Failure("b")
	l.Failure("c") // at the cap: not remembered
	if n := l.size(); n != 2 {
		t.Errorf("size = %d, want 2", n)
	}
	if ok, _ := l.Locked("c"); ok {
		t.Error("an untracked key should not be locked")
	}
}

func TestLockoutConcurrentUse(t *testing.T) {
	l, _ := newLockout(1000, time.Hour)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				l.Failure("shared")
				l.Locked("shared")
				if j%10 == 0 {
					l.Reset("shared")
				}
			}
		}()
	}
	wg.Wait()
}
