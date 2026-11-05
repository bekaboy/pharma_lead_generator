package services

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Verification of inbound webhooks from httpSMS.
//
// The API signs a request with the webhook's SigningKey as an HS256 JWT and
// sends it as "Authorization: Bearer <token>". Verification is not optional: an
// unauthenticated endpoint that can flip a contact's marketing consent is an
// open unsubscribe (or re-subscribe) button for anyone who finds the URL.

// WebhookClaims are the registered claims the API sets.
type WebhookClaims struct {
	Audience  []string `json:"aud"`
	ExpiresAt int64    `json:"exp"`
	IssuedAt  int64    `json:"iat"`
	NotBefore int64    `json:"nbf"`
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
}

// CloudEvent is the envelope the API posts. The API marshals the whole event,
// so the payload lives in data.
type CloudEvent struct {
	ID              string          `json:"id"`
	Type            string          `json:"type"`
	Source          string          `json:"source"`
	Time            time.Time       `json:"time"`
	DataContentType string          `json:"datacontenttype"`
	Data            json.RawMessage `json:"data"`
}

// MessagePhoneReceivedPayload is the data of a message.phone.received event.
type MessagePhoneReceivedPayload struct {
	MessageID string    `json:"message_id"`
	UserID    string    `json:"user_id"`
	Owner     string    `json:"owner"`
	Encrypted bool      `json:"encrypted"`
	Contact   string    `json:"contact"`
	Timestamp time.Time `json:"timestamp"`
	Content   string    `json:"content"`
	SIM       string    `json:"sim"`
}

// EventTypeMessagePhoneReceived is the event an inbound reply arrives as.
const EventTypeMessagePhoneReceived = "message.phone.received"

// ErrBadSignature is returned when a request cannot be attributed to the API.
var ErrBadSignature = errors.New("webhook signature is not valid")

// VerifyWebhookSignature validates the bearer token the API sends.
//
// The token is a three-part JWT signed HS256 with the shared signing key. The
// HMAC is recomputed and compared in constant time, and the expiry and not-before
// windows are both honoured -- the API allows ten minutes of clock skew in each
// direction, so a strict comparison would reject legitimate traffic.
func VerifyWebhookSignature(token, signingKey string, now time.Time) (*WebhookClaims, error) {
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "Bearer"))
	if token == "" || signingKey == "" {
		return nil, ErrBadSignature
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrBadSignature
	}

	signingInput := parts[0] + "." + parts[1]
	expected := signHS256(signingInput, signingKey)
	if !hmac.Equal([]byte(expected), []byte(parts[2])) {
		return nil, ErrBadSignature
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrBadSignature
	}

	var claims WebhookClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, ErrBadSignature
	}

	const skew = 10 * time.Minute
	if claims.ExpiresAt > 0 && now.After(time.Unix(claims.ExpiresAt, 0).Add(skew)) {
		return nil, errors.New("webhook signature has expired")
	}
	if claims.NotBefore > 0 && now.Before(time.Unix(claims.NotBefore, 0).Add(-skew)) {
		return nil, errors.New("webhook signature is not yet valid")
	}

	return &claims, nil
}

func signHS256(input, key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(input))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// ParseInboundEvent decodes and validates a webhook request, returning the
// reply payload when the event is one the bot handles.
//
// Anything else is reported as not-handled rather than as an error: the API
// delivers every event a webhook subscribes to, and being sent one we do not act
// on is normal, not a failure.
func ParseInboundEvent(r *http.Request, signingKey string) (*MessagePhoneReceivedPayload, bool, error) {
	if _, err := VerifyWebhookSignature(r.Header.Get("Authorization"), signingKey, time.Now()); err != nil {
		return nil, false, err
	}

	// The API sends the event type in a header as well as the body; the header
	// is the cheaper check, so an unrelated event never reaches the decoder.
	if t := r.Header.Get("X-Event-Type"); t != "" && t != EventTypeMessagePhoneReceived {
		return nil, false, nil
	}

	// Bounded: the API's requester does not limit its own body, and an
	// unauthenticated-shaped endpoint should not be an unbounded reader.
	var event CloudEvent
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(&event); err != nil {
		return nil, false, fmt.Errorf("decode webhook: %w", err)
	}

	if event.Type != "" && event.Type != EventTypeMessagePhoneReceived {
		return nil, false, nil
	}
	if len(event.Data) == 0 {
		return nil, false, nil
	}

	var payload MessagePhoneReceivedPayload
	if err := json.Unmarshal(event.Data, &payload); err != nil {
		return nil, false, fmt.Errorf("decode payload: %w", err)
	}
	if payload.Contact == "" {
		return nil, false, nil
	}
	return &payload, true, nil
}
