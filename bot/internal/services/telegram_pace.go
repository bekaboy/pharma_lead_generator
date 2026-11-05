package services

import (
	"context"
	"log"
	"math/rand"
	"sync"
	"time"
)

// Telegram direct messages.
//
// Telegram is free and carries images, which SMS cannot. A product photo is
// therefore only useful once a contact can be reached on Telegram -- the media
// library and the catalogue browsing are already in place, and this is what gives
// them somewhere to go.
//
// The risk here is not cost but the opposite: Telegram bans accounts that send
// unsolicited bulk messages. Every send therefore goes through a pacer with
// jitter, and a contact must have opted into the channel separately from SMS --
// consenting to an SMS is not consenting to a Telegram message.

// TelegramFloodLimits, from the Bot API's published guidance.
//
// Telegram throttles a bot at roughly 30 messages per second overall and about
// one per second per chat. Bulk marketing that ignores this gets the account
// restricted, and a restricted account cannot send at all -- which would take the
// whole deployment offline, not just this channel.
const (
	telegramGlobalPerSecond = 25
	telegramPerChatInterval = 2 * time.Second
	telegramJitter          = 400 * time.Millisecond
)

// TokenBucket is a rate limiter that refills continuously.
//
// A fixed-window counter lets a caller spend a whole window's allowance in its
// first millisecond, which is exactly the burst pattern Telegram penalises. A
// token bucket spreads the same volume out.
type TokenBucket struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	tokens  float64
	last    time.Time
	nowFn   func() time.Time
	jitter  time.Duration
	sleepFn func(ctx context.Context, d time.Duration) error
}

// NewTokenBucket returns a bucket allowing rate per second with the given burst.
func NewTokenBucket(rate, burst float64) *TokenBucket {
	if rate <= 0 {
		rate = 1
	}
	if burst <= 0 {
		burst = 1
	}
	now := time.Now()
	return &TokenBucket{
		rate:    rate,
		burst:   burst,
		tokens:  burst, // start full
		last:    now,
		nowFn:   time.Now,
		sleepFn: sleepCtx,
	}
}

// WithJitter adds a random delay to every wait, so a large send does not produce
// a recognisable metronome pattern.
func (b *TokenBucket) WithJitter(max time.Duration) *TokenBucket {
	if max < 0 {
		max = 0
	}
	b.mu.Lock()
	b.jitter = max
	b.mu.Unlock()
	return b
}

// WithClock replaces the clock and sleep, for tests.
func (b *TokenBucket) WithClock(now func() time.Time, sleep func(context.Context, time.Duration) error) *TokenBucket {
	b.mu.Lock()
	b.nowFn = now
	b.sleepFn = sleep
	b.last = now()
	b.mu.Unlock()
	return b
}

// Take consumes one token, blocking until one is available or ctx ends.
func (b *TokenBucket) Take(ctx context.Context) error {
	for {
		b.mu.Lock()
		now := b.nowFn()
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * b.rate
			if b.tokens > b.burst {
				b.tokens = b.burst
			}
			b.last = now
		}

		if b.tokens >= 1 {
			b.tokens--
			jitter := time.Duration(0)
			if b.jitter > 0 {
				jitter = time.Duration(rand.Int63n(int64(b.jitter) + 1))
			}
			b.mu.Unlock()

			if jitter > 0 {
				return b.sleepFn(ctx, jitter)
			}
			return nil
		}

		// Not enough tokens: wait for exactly one more to accrue.
		deficit := 1 - b.tokens
		wait := time.Duration(deficit / b.rate * float64(time.Second))
		b.mu.Unlock()

		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		if err := b.sleepFn(ctx, wait); err != nil {
			return err
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// perChatLimiter enforces the per-recipient interval.
//
// Distinct recipients may be messaged in parallel, but any one of them must not
// be messaged repeatedly in quick succession.
type perChatLimiter struct {
	mu   sync.Mutex
	last map[int64]time.Time
	now  func() time.Time
}

func newPerChatLimiter() *perChatLimiter {
	return &perChatLimiter{last: map[int64]time.Time{}, now: time.Now}
}

// wait blocks until chatID may be messaged again.
func (l *perChatLimiter) wait(ctx context.Context, chatID int64, interval time.Duration) error {
	l.mu.Lock()
	now := l.now()
	previous, seen := l.last[chatID]
	l.mu.Unlock()

	if seen {
		if gap := interval - now.Sub(previous); gap > 0 {
			if err := sleepCtx(ctx, gap); err != nil {
				return err
			}
		}
	}

	l.mu.Lock()
	l.last[chatID] = l.now()
	l.mu.Unlock()
	return nil
}

// prune drops entries that are old enough that their interval has certainly
// elapsed, so the map does not grow to one entry per contact ever messaged.
func (l *perChatLimiter) prune(interval time.Duration) {
	cutoff := l.now().Add(-interval * 2)
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, at := range l.last {
		if at.Before(cutoff) {
			delete(l.last, id)
		}
	}
}

// TelegramLimits configures the DM pacer.
type TelegramLimits struct {
	GlobalPerSecond float64
	PerChatInterval time.Duration
	Jitter          time.Duration
}

// NewTelegramLimits returns defaults sized below Telegram's published flood
// limits, with headroom.
func NewTelegramLimits() TelegramLimits {
	return TelegramLimits{
		GlobalPerSecond: telegramGlobalPerSecond,
		PerChatInterval: telegramPerChatInterval,
		Jitter:          telegramJitter,
	}
}

// DMPacer paces outbound direct messages.
//
// Two limits are enforced together: a global token bucket for the bot as a whole,
// and a per-recipient interval. Either alone is insufficient -- a global bucket
// allows a burst to one recipient, and a per-recipient limit allows a burst
// across many.
type DMPacer struct {
	global *TokenBucket
	chat   *perChatLimiter
	limits TelegramLimits

	mu     sync.Mutex
	sent   int
	dayKey string
	dayCap int
}

// NewDMPacer builds the pacer.
func NewDMPacer(limits TelegramLimits) *DMPacer {
	if limits.GlobalPerSecond <= 0 {
		limits = NewTelegramLimits()
	}
	return &DMPacer{
		global: NewTokenBucket(limits.GlobalPerSecond, limits.GlobalPerSecond).WithJitter(limits.Jitter),
		chat:   newPerChatLimiter(),
		limits: limits,
	}
}

// DailyCap returns the configured daily cap, 0 for unlimited.
func (d *DMPacer) DailyCap() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dayCap
}

// SetDailyCap sets the cap and resets the counter when it changes, so lowering
// it takes effect without waiting for the day to roll over.
func (d *DMPacer) SetDailyCap(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dayCap != n {
		d.dayCap = n
		d.sent = 0
	}
}

// Sent reports how many messages have gone out today.
func (d *DMPacer) Sent() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sent
}

// AllowBudget reserves one message from the day's allowance.
func (d *DMPacer) AllowBudget(now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dayCap <= 0 {
		return true
	}
	today := now.UTC().Format("2006-01-02")
	if d.dayKey != today {
		d.dayKey = today
		d.sent = 0
	}
	if d.sent >= d.dayCap {
		return false
	}
	d.sent++
	return true
}

// Refund returns an unspent reservation, used when a send turns out to be
// impossible.
func (d *DMPacer) Refund() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dayCap > 0 && d.sent > 0 {
		d.sent--
	}
}

// Wait blocks until a message to chatID may be sent.
func (d *DMPacer) Wait(ctx context.Context, chatID int64) error {
	if err := d.global.Take(ctx); err != nil {
		return err
	}
	return d.chat.wait(ctx, chatID, d.limits.PerChatInterval)
}

// Prune drops stale per-recipient entries.
func (d *DMPacer) Prune() {
	d.chat.prune(d.limits.PerChatInterval)
}

// StartJanitor prunes the per-recipient map periodically.
//
// Without it the map holds one entry for every contact ever messaged, which for
// a large catalogue is tens of thousands of entries that are never read again.
func (d *DMPacer) StartJanitor(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Hour
	}
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.Prune()
			}
		}
	}()
}

// logSkip records a message that was not sent, so a channel quietly dropping
// recipients is visible rather than inferred from a low sent count.
func logSkip(chatID int64, reason string) {
	log.Printf("telegram: not messaging %d: %s", chatID, reason)
}
