package services

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Telegram update dedupe.
//
// Telegram retries any update it does not get a 2xx for within ~60 seconds. The
// send path used to run inside the webhook handler, so a long operation held the
// request open past that window, Telegram redelivered the update, and the retry
// ran it twice -- twice the spend, twice the messages to the same pharmacy.
//
// Claiming the update id before the handler runs closes that: a redelivery is
// recognised and answered immediately.

// telegramUpdateRetention is how long a claim is remembered.
//
// Telegram's own retry window is about a minute, so this is generous. The rows
// are pruned by PruneTelegramUpdates rather than accumulating.
const telegramUpdateRetention = 24 * time.Hour

// ClaimTelegramUpdate records an update id, reporting whether this is the first
// time it has been seen.
//
// Returns true when the caller should process the update, false when it is a
// redelivery and must be ignored. The claim is committed even when the handler
// subsequently fails, which is the correct trade: a handler that genuinely threw
// will be retried by the operator, whereas a long-running one that merely held
// the connection open must not run twice.
func (c *SupabaseClient) ClaimTelegramUpdate(ctx context.Context, updateID int64, kind string) (bool, error) {
	tag, err := c.pool.Exec(ctx, `
		INSERT INTO telegram_updates (update_id, kind)
		VALUES ($1, $2)
		ON CONFLICT (update_id) DO NOTHING
	`, updateID, kind)
	if err != nil {
		return false, fmt.Errorf("claim update %d: %w", updateID, err)
	}
	return tag.RowsAffected() > 0, nil
}

// MarkTelegramUpdateApplied flags a claimed update as handled successfully.
func (c *SupabaseClient) MarkTelegramUpdateApplied(ctx context.Context, updateID int64) error {
	_, err := c.pool.Exec(ctx,
		`UPDATE telegram_updates SET applied = true WHERE update_id = $1`, updateID)
	return err
}

// PruneTelegramUpdates removes claims older than the retention window.
func (c *SupabaseClient) PruneTelegramUpdates(ctx context.Context, olderThan time.Duration) (int, error) {
	if olderThan <= 0 {
		olderThan = telegramUpdateRetention
	}
	tag, err := c.pool.Exec(ctx,
		`DELETE FROM telegram_updates WHERE created_at < now() - $1::interval`,
		fmt.Sprintf("%d seconds", int(olderThan.Seconds())))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ===================== SMS delivery errors =====================

// APIError is a non-2xx response from httpSMS, carrying the status so the
// sender can decide whether retrying could possibly help.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("api returned %d: %s", e.StatusCode, e.Body)
}

// Retryable reports whether trying again is worth the cost.
//
// Retrying a 4xx is pure waste: the request is malformed, the number is invalid,
// or the key is wrong, and none of those change on a second attempt. Worse, for a
// paid SMS a timeout is ambiguous -- the API may have accepted the message and
// the response may simply have been lost -- so an over-eager retry sends the
// same text twice.
//
// 429 and 5xx are genuinely transient (throttling, upstream hiccup), as is a
// transport error where no response arrived at all.
func (e *APIError) Retryable() bool {
	switch {
	case e.StatusCode == http.StatusTooManyRequests:
		return true
	case e.StatusCode >= 500:
		return true
	case e.StatusCode == 408: // request timeout
		return true
	default:
		return false
	}
}

// TransportError is a failure to obtain any HTTP response at all.
//
// It is always retryable, but with a caveat the sender has to respect: because
// no response arrived, the request may still have been processed. A retry can
// therefore duplicate a paid message, so the sender must send an idempotency
// reference and accept that an ambiguous failure may have succeeded.
type TransportError struct {
	Err error
}

func (e *TransportError) Error() string { return e.Err.Error() }
func (e *TransportError) Unwrap() error { return e.Err }

// Retryable reports whether the request should be attempted again.
func (e *TransportError) Retryable() bool { return true }

// Ambiguous reports whether the outcome is unknown.
func (e *TransportError) Ambiguous() bool { return true }

// RetryableError reports whether an error from the httpSMS client is worth
// retrying. Anything that is not a classified API or transport error is treated
// as permanent, so an unrecognised failure cannot produce an infinite retry loop
// against a paid endpoint.
func RetryableError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable()
	}
	var transportErr *TransportError
	if errors.As(err, &transportErr) {
		return transportErr.Retryable()
	}
	// Context cancellation and deadline expiry are the caller's decision, not
	// something to retry around.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return false
}

// AmbiguousDelivery reports whether an error leaves it unknown whether the
// message was accepted. The caller must not blindly resend in that case without
// an idempotency reference.
func AmbiguousDelivery(err error) bool {
	var transportErr *TransportError
	return errors.As(err, &transportErr)
}

// classifyHTTPSMSError wraps a raw send failure in the type that carries the
// retry decision.
func classifyHTTPSMSError(statusCode int, body []byte) error {
	return &APIError{StatusCode: statusCode, Body: summarise(body)}
}

// httpStatusErrorf builds a permanent client-side error, for problems detected
// before the request is sent.
func httpStatusErrorf(status int, format string, args ...any) error {
	return &APIError{StatusCode: status, Body: fmt.Sprintf(format, args...)}
}
