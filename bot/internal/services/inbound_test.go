package services

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A contact who agreed to be messaged can still decide to stop. Missing that is
// a consent failure, so these cases are deliberately blunt about which replies
// count as an opt-out.
func TestMatchKeywordStop(t *testing.T) {
	optOut := []string{
		"STOP", "stop", "Stop.", "stop!", " stop ",
		"stopall", "stopallmessages", "STOP ALL",
		"unsubscribe", "UNSUBSCRIBE", "un-subscribe",
		"opt out", "optout", "cancel", "end", "quit", "remove",
		"Please stop sending me offers", "stop this",
		"remove me", "do not contact",
	}
	for _, reply := range optOut {
		k, ok := MatchKeyword(reply)
		if !ok || k.Code != "stop" {
			t.Errorf("MatchKeyword(%q) = %q (matched=%v), want the opt-out intent", reply, k.Code, ok)
		}
	}
}

// "stop" must be its own word. A message that merely contains the letters, or
// contains them inside another word, is not an opt-out and treating it as one
// would silently drop a paying contact.
func TestMatchKeywordStopIsWordBounded(t *testing.T) {
	for _, reply := range []string{
		"stopwatch for sale?",
		"unstoppable team",
		"the stopping point",
		"cancelled cheque attached",
	} {
		if k, ok := MatchKeyword(reply); ok && k.Code == "stop" {
			t.Errorf("MatchKeyword(%q) matched the opt-out intent; it must be word-bounded", reply)
		}
	}
}

func TestMatchKeywordIntent(t *testing.T) {
	cases := []struct {
		reply string
		want  string
	}{
		{"what is the price?", "price"},
		{"How much for paracetamol?", "price"},
		{"PRICE PLEASE", "price"},
		{"yes", "interested"},
		{"interested", "interested"},
		{"send more info", "interested"},
		{"I want to order", "quote"},
		{"can you supply 100 boxes?", "quote"},
		{"call me", "callback"},
		{"please call back", "callback"},
	}
	for _, tc := range cases {
		k, ok := MatchKeyword(tc.reply)
		if !ok {
			t.Errorf("MatchKeyword(%q) matched nothing, want %q", tc.reply, tc.want)
			continue
		}
		if k.Code != tc.want {
			t.Errorf("MatchKeyword(%q) = %q, want %q", tc.reply, k.Code, tc.want)
		}
	}
}

// The most specific match wins, so a price question is reported as such rather
// than collapsing into the generic "interested".
func TestMatchKeywordPrefersSpecific(t *testing.T) {
	k, ok := MatchKeyword("how much is it and I am interested")
	if !ok {
		t.Fatal("expected a match")
	}
	if k.Code != "price" {
		t.Errorf("got %q, want the more specific 'price'", k.Code)
	}
}

func TestMatchKeywordNoMatch(t *testing.T) {
	for _, reply := range []string{
		"", "   ",
		// "ok" and "stock": a bare, ambiguous reply is not an intent, and
		// substring matching used to make "we already have stock" match "ok".
		"ok", "okay", "sure", "thank you", "we already have stock",
	} {
		if k, ok := MatchKeyword(reply); ok && k.Code != "" {
			t.Errorf("MatchKeyword(%q) matched %q, want no intent", reply, k.Code)
		}
	}
}

// The API signs with the webhook's SigningKey as an HS256 JWT. Verification is
// not optional: the endpoint can flip a contact's marketing consent, so an
// unauthenticated one is an open unsubscribe button.
func TestVerifyWebhookSignature(t *testing.T) {
	key := "signing-key"
	now := time.Now()

	valid := makeToken(t, key, WebhookClaims{
		Audience:  []string{"https://example.test/inbound/sms"},
		ExpiresAt: now.Add(5 * time.Minute).Unix(),
		IssuedAt:  now.Unix(),
		NotBefore: now.Add(-time.Minute).Unix(),
		Issuer:    "api.httpsms.com",
		Subject:   "user-1",
	})

	claims, err := VerifyWebhookSignature(valid, key, now)
	if err != nil {
		t.Fatalf("a valid signature was rejected: %v", err)
	}
	if claims.Subject != "user-1" {
		t.Errorf("subject = %q", claims.Subject)
	}
}

func TestVerifyWebhookSignatureRejects(t *testing.T) {
	key := "signing-key"
	now := time.Now()
	valid := makeToken(t, key, WebhookClaims{
		ExpiresAt: now.Add(5 * time.Minute).Unix(),
		NotBefore: now.Add(-time.Minute).Unix(),
	})

	cases := []struct {
		name, token, signKey string
	}{
		{"wrong key", valid, "other-key"},
		{"empty key", valid, ""},
		{"empty token", "", key},
		{"not a jwt", "garbage", key},
		{"two parts", "a.b", key},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := VerifyWebhookSignature(tc.token, tc.signKey, now); err == nil {
				t.Error("expected the signature to be rejected")
			}
		})
	}
}

func TestVerifyWebhookSignatureExpiry(t *testing.T) {
	key := "signing-key"
	now := time.Now()

	// Comfortably past expiry, well beyond the allowed clock skew.
	expired := makeToken(t, key, WebhookClaims{
		ExpiresAt: now.Add(-2 * time.Hour).Unix(),
		NotBefore: now.Add(-3 * time.Hour).Unix(),
	})
	if _, err := VerifyWebhookSignature(expired, key, now); err == nil {
		t.Error("an expired signature must be rejected")
	}

	// Recently expired: the API allows ten minutes of skew in each direction,
	// so this must still be accepted or legitimate traffic is dropped.
	recentlyExpired := makeToken(t, key, WebhookClaims{
		ExpiresAt: now.Add(-2 * time.Minute).Unix(),
		NotBefore: now.Add(-12 * time.Minute).Unix(),
	})
	if _, err := VerifyWebhookSignature(recentlyExpired, key, now); err != nil {
		t.Errorf("a token inside the skew window was rejected: %v", err)
	}
}

func TestVerifyWebhookSignatureAcceptsBearerPrefix(t *testing.T) {
	key := "signing-key"
	now := time.Now()
	token := makeToken(t, key, WebhookClaims{ExpiresAt: now.Add(time.Minute).Unix()})
	if _, err := VerifyWebhookSignature("Bearer "+token, key, now); err != nil {
		t.Errorf("the Bearer prefix should be stripped, got %v", err)
	}
}

func TestParseInboundEvent(t *testing.T) {
	key := "signing-key"
	now := time.Now()

	payload, _ := json.Marshal(MessagePhoneReceivedPayload{
		MessageID: "msg-1",
		Contact:   "+251911000001",
		Content:   "STOP",
	})
	event, _ := json.Marshal(CloudEvent{
		ID:   "evt-1",
		Type: EventTypeMessagePhoneReceived,
		Data: payload,
	})

	r := httptest.NewRequest(http.MethodPost, "/inbound/sms", strings.NewReader(string(event)))
	r.Header.Set("Authorization", "Bearer "+makeToken(t, key, WebhookClaims{
		ExpiresAt: now.Add(time.Minute).Unix(),
	}))
	r.Header.Set("Content-Type", "application/json")

	got, relevant, err := ParseInboundEvent(r, key)
	if err != nil {
		t.Fatalf("a valid event was rejected: %v", err)
	}
	if !relevant {
		t.Fatal("expected the event to be relevant")
	}
	if got.Contact != "+251911000001" || got.Content != "STOP" {
		t.Errorf("payload = %+v", got)
	}
}

// The API subscribes a webhook to a set of events and will deliver any of them.
// Being sent one the bot does not act on is normal, not a failure.
func TestParseInboundEventIgnoresOtherEventTypes(t *testing.T) {
	key := "signing-key"
	now := time.Now()
	event, _ := json.Marshal(CloudEvent{ID: "evt-1", Type: "message.phone.sent", Data: []byte(`{}`)})

	r := httptest.NewRequest(http.MethodPost, "/inbound/sms", strings.NewReader(string(event)))
	r.Header.Set("Authorization", "Bearer "+makeToken(t, key, WebhookClaims{
		ExpiresAt: now.Add(time.Minute).Unix(),
	}))
	r.Header.Set("X-Event-Type", "message.phone.sent")

	_, relevant, err := ParseInboundEvent(r, key)
	if err != nil {
		t.Fatalf("an unrelated event should not be an error: %v", err)
	}
	if relevant {
		t.Error("an unrelated event must not be reported as relevant")
	}
}

func TestParseInboundEventRejectsUnsigned(t *testing.T) {
	event, _ := json.Marshal(CloudEvent{ID: "evt-1", Type: EventTypeMessagePhoneReceived})
	r := httptest.NewRequest(http.MethodPost, "/inbound/sms", strings.NewReader(string(event)))

	if _, _, err := ParseInboundEvent(r, "signing-key"); err == nil {
		t.Fatal("an unsigned request must be rejected")
	}
}

func makeToken(t *testing.T, key string, claims WebhookClaims) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return header + "." + payload + "." + signHS256(header+"."+payload, key)
}

func TestInboundListenAddrDefaultsToLoopback(t *testing.T) {
	t.Setenv("INBOUND_LISTEN_ADDR", "")
	addr := InboundListenAddr()
	// Binding to loopback keeps a consent-changing endpoint off the network;
	// it is reached through the tunnel instead.
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Errorf("default listen address = %q, want loopback", addr)
	}
}
