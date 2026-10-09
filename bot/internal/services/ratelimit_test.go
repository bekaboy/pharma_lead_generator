package services

import (
	"context"
	"testing"
	"time"
)

func TestRateLimiterPacesSends(t *testing.T) {
	// 20 messages/second over 5 sends must take at least ~200ms.
	limiter := NewRateLimiter(20, 1000, time.Hour) // huge pause so it doesn't interfere
	start := time.Now()
	for i := 0; i < 5; i++ {
		if err := limiter.Wait(context.Background()); err != nil {
			t.Fatalf("wait %d: %v", i, err)
		}
	}
	elapsed := time.Since(start)

	if elapsed < 150*time.Millisecond {
		t.Fatalf("5 sends at 20/s took %v; expected it to be paced (~200ms)", elapsed)
	}
	if got := limiter.SentCount(); got != 5 {
		t.Fatalf("SentCount() = %d, want 5", got)
	}
}

func TestRateLimiterPausesEveryN(t *testing.T) {
	// pauseEvery=3, pause 60ms: sends 1,2 fast; the 3rd triggers a 60ms pause.
	limiter := NewRateLimiter(1000, 3, 60*time.Millisecond)
	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := limiter.Wait(context.Background()); err != nil {
			t.Fatalf("wait %d: %v", i, err)
		}
	}
	elapsed := time.Since(start)

	if elapsed < 50*time.Millisecond {
		t.Fatalf("3 sends with pauseEvery=3 took %v; expected a ~60ms pause on the 3rd", elapsed)
	}
}

func TestRateLimiterReset(t *testing.T) {
	limiter := NewRateLimiter(1, 100, time.Hour)
	for i := 0; i < 5; i++ {
		_ = limiter.Wait(context.Background())
	}
	limiter.Reset()
	if got := limiter.SentCount(); got != 0 {
		t.Fatalf("after Reset, SentCount() = %d, want 0", got)
	}
}

func TestDailyBudgetEnforcesMax(t *testing.T) {
	b := NewDailyBudget(3, func() time.Time {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	})

	for i := 0; i < 3; i++ {
		if !b.Allow() {
			t.Fatalf("Allow() = false on call %d, want true within budget", i+1)
		}
	}
	if b.Allow() {
		t.Fatal("Allow() = true after budget exhausted, want false")
	}
	if got := b.Used(); got != 3 {
		t.Fatalf("Used() = %d, want 3", got)
	}
	if got := b.Remaining(); got != 0 {
		t.Fatalf("Remaining() = %d, want 0", got)
	}
}

func TestDailyBudgetResetsNextDay(t *testing.T) {
	current := time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC)
	b := NewDailyBudget(2, func() time.Time { return current })

	if !b.Allow() || !b.Allow() {
		t.Fatal("expected two allowed sends on day 1")
	}
	if b.Allow() {
		t.Fatal("expected the third send to be denied on day 1")
	}

	// Roll over past UTC midnight.
	current = current.Add(2 * time.Hour)
	if !b.Allow() {
		t.Fatal("Allow() = false on a new UTC day, want true")
	}
}

func TestDailyBudgetUnlimited(t *testing.T) {
	b := NewDailyBudget(0, nil)
	for i := 0; i < 100; i++ {
		if !b.Allow() {
			t.Fatalf("unlimited budget denied send %d", i+1)
		}
	}
	if b.Remaining() != -1 {
		t.Fatalf("Remaining() = %d, want -1 for unlimited", b.Remaining())
	}
}

func TestFormatProgress(t *testing.T) {
	p := &CampaignProgress{Total: 100, Delivered: 40, Sent: 55, Failed: 5, Pending: 0}
	got := p.FormatProgress()
	for _, want := range []string{"40/100", "55", "5"} {
		if !contains(got, want) {
			t.Fatalf("FormatProgress() = %q, missing %q", got, want)
		}
	}

	empty := &CampaignProgress{}
	if got := empty.FormatProgress(); got != "no recipients queued" {
		t.Fatalf("empty FormatProgress() = %q, want %q", got, "no recipients queued")
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
