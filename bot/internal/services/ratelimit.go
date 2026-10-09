package services

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Rate limiter for outbound SMS. httpSMS carriers and regulators expect senders
// to pace themselves; bursting thousands of messages triggers throttling and
// deliverability penalties far more often than it speeds anything up.
type RateLimiter struct {
	mu sync.Mutex
	// interval is the enforced gap between the start of two consecutive sends.
	interval time.Duration
	// pauseEvery is how many messages to send before pausing.
	pauseEvery int
	// pauseFor is how long to hold after each pauseEvery messages.
	pauseFor time.Duration

	sent    int
	last    time.Time
	started bool
}

// NewRateLimiter returns a limiter pacing at perSecond messages/second, pausing
// pauseFor after every pauseEvery messages. perSecond <= 0 falls back to 2/s.
func NewRateLimiter(perSecond int, pauseEvery int, pauseFor time.Duration) *RateLimiter {
	if perSecond <= 0 {
		perSecond = 2
	}
	if pauseEvery <= 0 {
		pauseEvery = 50
	}
	if pauseFor <= 0 {
		pauseFor = 5 * time.Second
	}
	return &RateLimiter{
		interval:   time.Second / time.Duration(perSecond),
		pauseEvery: pauseEvery,
		pauseFor:   pauseFor,
	}
}

// Wait blocks until the caller may send the next message. It enforces both the
// steady interval and the periodic pause, and is safe for concurrent use.
func (r *RateLimiter) Wait(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()

	// The very first message goes immediately.
	if r.started {
		wait := r.interval - now.Sub(r.last)
		if wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			now = time.Now()
		}
	} else {
		r.started = true
	}

	// Count this send, and pause on every pauseEvery-th.
	r.sent++
	if r.sent%r.pauseEvery == 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.pauseFor):
		}
	}

	r.last = time.Now()
	return nil
}

// Reset clears pacing state so a resumed worker does not immediately pause.
func (r *RateLimiter) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = 0
	r.started = false
	r.last = time.Time{}
}

// SentCount reports how many messages the limiter has paced.
func (r *RateLimiter) SentCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sent
}

// DailyBudget caps how many messages may be sent in a UTC day, so a runaway
// retry loop cannot burn an entire month's allowance in one afternoon.
type DailyBudget struct {
	mu     sync.Mutex
	max    int
	used   int
	dayKey string
	nowFn  func() time.Time
}

// NewDailyBudget returns a budget of max messages per UTC day. max <= 0 means
// unlimited.
func NewDailyBudget(max int, nowFn func() time.Time) *DailyBudget {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &DailyBudget{max: max, nowFn: nowFn}
}

// Allow reserves one message, reporting whether it fits in today's budget.
func (b *DailyBudget) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.max <= 0 {
		return true
	}

	today := b.nowFn().UTC().Format("2006-01-02")
	if b.dayKey != today {
		// New UTC day: the allowance resets.
		b.dayKey = today
		b.used = 0
	}

	if b.used >= b.max {
		return false
	}
	b.used++
	return true
}

// Used reports how many messages have been sent today.
func (b *DailyBudget) Used() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	today := b.nowFn().UTC().Format("2006-01-02")
	if b.dayKey != today {
		return 0
	}
	return b.used
}

// Remaining reports how many messages are left today (unlimited if max <= 0).
func (b *DailyBudget) Remaining() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.max <= 0 {
		return -1
	}
	today := b.nowFn().UTC().Format("2006-01-02")
	if b.dayKey != today {
		return b.max
	}
	left := b.max - b.used
	if left < 0 {
		return 0
	}
	return left
}

// String renders the budget for operator-facing messages.
func (b *DailyBudget) String() string {
	if b.max <= 0 {
		return "no daily limit"
	}
	return fmt.Sprintf("%d/%d used today", b.Used(), b.max)
}
