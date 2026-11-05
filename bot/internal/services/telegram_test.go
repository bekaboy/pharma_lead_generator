package services

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A token bucket must not let a caller spend a whole window's allowance in its
// first millisecond. That burst is exactly the pattern Telegram penalises, and
// a restricted bot cannot send at all -- the whole deployment goes dark, not
// just this channel.
func TestTokenBucketSpacesOutBursts(t *testing.T) {
	now := time.Now()
	var slept []time.Duration
	b := NewTokenBucket(5, 1). // 5/s, burst 1
					WithClock(func() time.Time { return now }, func(ctx context.Context, d time.Duration) error {
			slept = append(slept, d)
			// Advance the clock by exactly what was asked for, so the test
			// measures pacing rather than wall-clock.
			now = now.Add(d)
			return nil
		})

	for i := 0; i < 4; i++ {
		if err := b.Take(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	// The first token comes from the initial burst; the rest must each wait for
	// the bucket to refill.
	if len(slept) < 3 {
		t.Fatalf("expected paced waits between sends, got %v", slept)
	}
	for i, d := range slept {
		if d <= 0 {
			t.Errorf("wait %d was %v, which does not pace anything", i, d)
		}
	}
}

func TestTokenBucketFirstTakeIsImmediate(t *testing.T) {
	now := time.Now()
	slept := 0
	b := NewTokenBucket(1, 1).WithClock(func() time.Time { return now },
		func(context.Context, time.Duration) error { slept++; return nil })

	if err := b.Take(context.Background()); err != nil {
		t.Fatal(err)
	}
	if slept != 0 {
		t.Error("the first message should not wait; the bucket starts full")
	}
}

// The bucket must respect a cancelled context rather than sleeping through it,
// or a shutdown stalls behind the rate limiter.
func TestTokenBucketHonoursCancellation(t *testing.T) {
	now := time.Now()
	// A sleep that succeeds normally, so the bucket can be drained, and returns
	// the context error once the context is cancelled.
	ctx, cancel := context.WithCancel(context.Background())
	sleep := func(c context.Context, d time.Duration) error {
		now = now.Add(d)
		return c.Err()
	}
	b := NewTokenBucket(1, 1).WithClock(func() time.Time { return now }, sleep)

	// The first take uses the initial burst and does not sleep.
	if err := b.Take(ctx); err != nil {
		t.Fatal(err)
	}
	// The second must wait, and that wait is where cancellation must land.
	cancel()
	if err := b.Take(ctx); err == nil {
		t.Error("a cancelled context should abort the wait rather than sleeping through it")
	}
}

// Telegram's flood limits are roughly 30 messages/second overall. The default
// must sit below that, with headroom, or the account gets restricted.
func TestTelegramLimitsStayUnderFloodLimits(t *testing.T) {
	l := NewTelegramLimits()
	if l.GlobalPerSecond >= 30 {
		t.Errorf("global rate %f/s is at or above Telegram's ~30/s flood limit", l.GlobalPerSecond)
	}
	if l.PerChatInterval < time.Second {
		t.Errorf("per-chat interval %v is under Telegram's ~1/s per-chat limit", l.PerChatInterval)
	}
	if l.Jitter <= 0 {
		t.Error("jitter should be non-zero; a metronome pattern is recognisable")
	}
}

// A large send must not produce a recognisable rhythm, and the per-recipient
// map must not grow without bound.
func TestDMPacerPrunesStaleRecipients(t *testing.T) {
	now := time.Now()
	p := NewDMPacer(NewTelegramLimits())
	p.chat.now = func() time.Time { return now }

	for i := 0; i < 100; i++ {
		_ = p.chat.wait(context.Background(), int64(i), time.Second)
	}
	if len(p.chat.last) != 100 {
		t.Fatalf("expected 100 entries, got %d", len(p.chat.last))
	}

	// Nothing is stale yet.
	p.Prune()
	if len(p.chat.last) != 100 {
		t.Errorf("prune removed live entries: %d left", len(p.chat.last))
	}

	// Move past the window; everything should be dropped.
	now = now.Add(time.Hour)
	p.Prune()
	if len(p.chat.last) != 0 {
		t.Errorf("stale entries were kept: %d", len(p.chat.last))
	}
}

// The daily cap is the only thing bounding a runaway retry against a paid
// platform. It must actually count.
func TestDMPacerDailyCap(t *testing.T) {
	p := NewDMPacer(NewTelegramLimits())
	p.SetDailyCap(3)

	day := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if !p.AllowBudget(day) {
			t.Fatalf("send %d should be within budget", i+1)
		}
	}
	if p.AllowBudget(day) {
		t.Error("the fourth send must be refused")
	}
	if p.Sent() != 3 {
		t.Errorf("sent = %d, want 3", p.Sent())
	}

	// A new UTC day resets it.
	if !p.AllowBudget(day.Add(24 * time.Hour)) {
		t.Error("the allowance should reset on a new day")
	}
}

func TestDMPacerDailyCapUnlimited(t *testing.T) {
	p := NewDMPacer(NewTelegramLimits())
	p.SetDailyCap(0)
	for i := 0; i < 1000; i++ {
		if !p.AllowBudget(time.Now()) {
			t.Fatal("a zero cap means unlimited, not zero")
		}
	}
}

// Lowering the cap must take effect immediately, not at the next day rollover.
func TestDMPacerCapChangeResetsCounter(t *testing.T) {
	p := NewDMPacer(NewTelegramLimits())
	p.SetDailyCap(100)
	day := time.Now()
	for i := 0; i < 50; i++ {
		p.AllowBudget(day)
	}

	p.SetDailyCap(10)
	if p.Sent() != 0 {
		t.Errorf("sent = %d, want 0 after lowering the cap", p.Sent())
	}
}

// A send that turns out to be impossible must not consume the day's allowance.
func TestDMPacerRefund(t *testing.T) {
	p := NewDMPacer(NewTelegramLimits())
	p.SetDailyCap(2)
	day := time.Now()

	p.AllowBudget(day)
	p.AllowBudget(day)
	if p.AllowBudget(day) {
		t.Fatal("expected the budget to be exhausted")
	}

	p.Refund()
	if !p.AllowBudget(day) {
		t.Error("a refunded send should free a slot")
	}
}

// Telegram silently drops a callback_data over 64 bytes and the button arrives
// dead, so the payload has to be checked where the problem can be reported.
func TestLeadCallbackFitsTelegramBudget(t *testing.T) {
	const budget = telegramCallbackLimit
	// The longest realistic phone is a full E.164 number.
	for _, phone := range []string{"+251911000001", "+123456789012345", "+999999999999999"} {
		for _, action := range []string{LeadQuote, LeadNotInterested, LeadCallbackReq} {
			data := BuildLeadCallback(phone, action)
			if len(data) > budget {
				t.Errorf("callback %q is %d bytes, over Telegram's %d", data, len(data), budget)
			}
		}
	}
}

func TestLeadCallbackRoundTrip(t *testing.T) {
	data := BuildLeadCallback("+251911000001", LeadQuote)
	phone, action, ok := ParseLeadCallback(data)
	if !ok {
		t.Fatalf("could not decode %q", data)
	}
	if phone != "+251911000001" || action != LeadQuote {
		t.Errorf("decoded %q/%q", phone, action)
	}
}

func TestParseLeadCallbackRejectsMalformed(t *testing.T) {
	for _, bad := range []string{
		"", "lead", "lead:phone", "lead::quote", "lead:phone:",
		"other:+251911000001:quote", "lead:a:b:c",
	} {
		if _, _, ok := ParseLeadCallback(bad); ok {
			t.Errorf("ParseLeadCallback(%q) should have failed", bad)
		}
	}
}

// "Not interested" is a withdrawal of consent, not a note. Recording it as a
// note would leave the contact eligible for the next send.
func TestLeadEventTypeTreatsNotInterestedAsOptOut(t *testing.T) {
	eventType, _, ok := LeadEventType(LeadNotInterested)
	if !ok {
		t.Fatal("the not-interested action should be recognised")
	}
	if eventType != EventConsentWithdrawn {
		t.Errorf("event = %q, want %q", eventType, EventConsentWithdrawn)
	}
}

func TestLeadEventTypeUnknown(t *testing.T) {
	if _, _, ok := LeadEventType("something-else"); ok {
		t.Error("an unknown action must not be recognised")
	}
}

func TestLeadActionsCoverEveryButton(t *testing.T) {
	actions := LeadActions("+251911000001")
	if len(actions) == 0 {
		t.Fatal("expected action buttons")
	}
	for _, a := range actions {
		phone, action, ok := ParseLeadCallback(a.Data)
		if !ok {
			t.Errorf("button %q does not decode", a.Data)
			continue
		}
		if phone != "+251911000001" {
			t.Errorf("button carries phone %q", phone)
		}
		if _, _, ok := LeadEventType(action); !ok {
			t.Errorf("button %q maps to no known event", action)
		}
		if a.Text == "" {
			t.Errorf("button %q has no label", action)
		}
	}
}

// A caption cut mid-character renders as a replacement glyph, which a contact
// reads as a bug in the message.
func TestTruncateCaptionKeepsValidUTF8(t *testing.T) {
	amharic := strings.Repeat("፡", 2000) // 3 bytes each
	got := truncateCaption(amharic)
	if strings.ContainsRune(got, '�') {
		t.Error("the caption was cut mid-character")
	}
	if len(got) > telegramCaptionLimit+4 {
		t.Errorf("caption is %d bytes, want at most about %d", len(got), telegramCaptionLimit)
	}
}

func TestTruncateCaptionShortInputUntouched(t *testing.T) {
	if got := truncateCaption("  hello  "); got != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestSelfLinkRoundTrip(t *testing.T) {
	payload := SelfLinkPayload("+251911000001")
	phone, ok := ParseSelfLink(payload)
	if !ok {
		t.Fatalf("could not decode %q", payload)
	}
	if phone != "+251911000001" {
		t.Errorf("phone = %q, want it back exactly", phone)
	}
}

// A "+" in a URL query value decodes as a space, so a raw phone number in a
// deep link arrives corrupted and the lookup silently finds nothing.
func TestSelfLinkPayloadIsURLSafe(t *testing.T) {
	payload := SelfLinkPayload("+251911000001")
	if strings.ContainsAny(payload, "+/=") {
		t.Errorf("payload %q contains a character that does not survive a URL", payload)
	}
	if strings.Contains(payload, " ") {
		t.Errorf("payload %q contains a space", payload)
	}
}

func TestParseSelfLinkAcceptsLegacyPlainNumber(t *testing.T) {
	// A literal number is accepted for links already sent out.
	phone, ok := ParseSelfLink("b_+251911000001")
	if !ok || phone != "+251911000001" {
		t.Errorf("ParseSelfLink = %q, %v", phone, ok)
	}
}

func TestParseSelfLinkRejects(t *testing.T) {
	for _, bad := range []string{"", "buy_", "something", "BUY_", "buy_ "} {
		if _, ok := ParseSelfLink(bad); ok {
			t.Errorf("ParseSelfLink(%q) should have failed", bad)
		}
	}
}
