package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type HTTPSMSClient struct {
	baseURL string
	apiKey  string
	from    string
	client  *http.Client
}

func NewHTTPSMSClient(baseURL, apiKey, from string) *HTTPSMSClient {
	return &HTTPSMSClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		from:    from,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// SMSSendRequest matches the httpSMS API payload. The API validates "to",
// "from" and "content" as required, so From must be a registered sender number.
//
// RequestID is an operator-supplied label the API stores alongside the message
// and indexes for search. It is not a server-side idempotency key -- the API
// groups and filters on it but does not deduplicate -- so the bot's own ledger
// claim remains the real guard against sending twice.
type SMSSendRequest struct {
	From      string     `json:"from"`
	To        string     `json:"to"`
	Content   string     `json:"content"`
	Encrypted bool       `json:"encrypted,omitempty"`
	RequestID string     `json:"request_id,omitempty"`
	SendAt    *time.Time `json:"send_at,omitempty"`
}

type SMSSendResponse struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	To      string `json:"to"`
	From    string `json:"from"`
	Owner   string `json:"owner"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// SendSMS posts a single message. The API exposes POST /v1/messages/send and
// authenticates with the x-api-key header, not an Authorization bearer token.
//
// requestID is an optional traceable label, typically the ledger row id, so a
// message handed to the API can be tied back to the recipient record that
// produced it.
func (c *HTTPSMSClient) SendSMS(ctx context.Context, to, content, requestID string) (*SMSSendResponse, error) {
	return c.SendScheduled(ctx, to, content, requestID, nil)
}

// SendScheduled posts a message with an optional scheduled send time.
// If sendAt is nil, the message is sent immediately.
func (c *HTTPSMSClient) SendScheduled(ctx context.Context, to, content, requestID string, sendAt *time.Time) (*SMSSendResponse, error) {
	return c.send(ctx, SMSSendRequest{From: c.from, To: to, Content: content, RequestID: requestID, SendAt: sendAt})
}

func (c *HTTPSMSClient) send(ctx context.Context, payload SMSSendRequest) (*SMSSendResponse, error) {
	if payload.From == "" {
		return nil, httpStatusErrorf(http.StatusInternalServerError,
			"no sender number configured: set HTTPSMS_FROM to a phone number registered with the API")
	}
	// The limit is a BYTE count, not a character count: the API validates it
	// with govalidator's "max" rule, which is reflect.Value.Len(), and for a
	// string that is the number of bytes. Counting runes here would let a
	// message through that the API then rejects, and would reject Amharic text
	// that fits comfortably.
	if n := len(payload.Content); n > MaxSMSBytes {
		return nil, httpStatusErrorf(http.StatusUnprocessableEntity,
			"message is %d bytes, the API allows at most %d", n, MaxSMSBytes)
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/messages/send", bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.apiKey)

	resp, err := c.client.Do(req)
	if err != nil {
		// No response arrived. Classified separately because the outcome is
		// unknown: the API may have accepted the message and the reply may
		// simply have been lost, so a retry can duplicate a paid SMS.
		return nil, &TransportError{Err: fmt.Errorf("do request: %w", err)}
	}
	defer resp.Body.Close()

	// Bounded: a misbehaving endpoint must not be able to exhaust memory here.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, &TransportError{Err: fmt.Errorf("read body: %w", err)}
	}

	if resp.StatusCode >= 400 {
		return nil, classifyHTTPSMSError(resp.StatusCode, body)
	}

	var result SMSSendResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, httpStatusErrorf(http.StatusBadGateway,
			"unreadable response (body=%s): %v", summarise(body), err)
	}
	return &result, nil
}

// MaxSMSBytes is the httpSMS content limit, in bytes.
const MaxSMSBytes = 2048

// TruncateToMaxBytes shortens s to at most limit bytes without splitting a
// multi-byte character.
//
// A plain s[:limit] can cut an Amharic or emoji character in half, producing
// invalid UTF-8 that renders as replacement characters on the handset. The cut
// is therefore backed off to the nearest rune boundary. The limit itself stays a
// byte count because that is what the API enforces.
func TruncateToMaxBytes(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}

	cut := s[:limit]
	// At most 3 trailing bytes can be a partial character, since a rune is at
	// most 4 bytes. Dropping them lands on a boundary.
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// maxResponseBounds the response read. The send response is a small JSON object;
// anything larger indicates a misrouted endpoint.
const maxResponseBytes = 1 << 20

// summarise keeps API error bodies readable in logs without dumping payloads.
func summarise(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

// SendBulkSMS sends messages with bounded concurrency and waits for every
// goroutine before returning, so no result is silently dropped.
func (c *HTTPSMSClient) SendBulkSMS(ctx context.Context, messages []SMSSendRequest) ([]SMSSendResponse, error) {
	if len(messages) == 0 {
		return nil, nil
	}

	const concurrency = 5
	results := make([]SMSSendResponse, len(messages))

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for i := range messages {
		// Callers naturally supply only the recipient and body, so fill in the
		// configured sender rather than failing every request.
		if messages[i].From == "" {
			messages[i].From = c.from
		}

		wg.Add(1)
		go func(idx int, m SMSSendRequest) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			res, err := c.send(ctx, m)
			if err != nil {
				results[idx] = SMSSendResponse{To: m.To, Status: "failed", Error: err.Error()}
				return
			}
			results[idx] = *res
		}(i, messages[i])
	}

	wg.Wait()
	return results, nil
}

func (c *HTTPSMSClient) HealthCheck(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check failed: %d", resp.StatusCode)
	}
	return nil
}

// RetryMessage requeues a failed or expired message via the API.
// POST /v1/messages/:messageID/retry
func (c *HTTPSMSClient) RetryMessage(ctx context.Context, messageID string) (*SMSSendResponse, error) {
	jsonData, err := json.Marshal(map[string]string{})
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/messages/"+messageID+"/retry", bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.apiKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, &TransportError{Err: fmt.Errorf("do request: %w", err)}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, &TransportError{Err: fmt.Errorf("read body: %w", err)}
	}

	if resp.StatusCode >= 400 {
		return nil, classifyHTTPSMSError(resp.StatusCode, body)
	}

	var result SMSSendResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, httpStatusErrorf(http.StatusBadGateway,
			"unreadable response (body=%s): %v", summarise(body), err)
	}
	return &result, nil
}

// WorkspaceStats holds aggregated statistics for a workspace.
type WorkspaceStats struct {
	OrgsActive       int
	OrgsPending      int
	OrgsSuspended    int
	ProductsTotal    int
	ProductsApproved int
	ProductsPending  int
	ProductsRejected int
	MessagesSent7d   int
	MessagesFailed7d int
	MessagesPending  int
	OptOuts7d        int
	PendingApprovals int
	CsvFiles         int
	CsvContacts      int
}

// GetStats fetches workspace statistics from the API.
// GET /v1/stats
func (c *HTTPSMSClient) GetStats(ctx context.Context) (*WorkspaceStats, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/stats", nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("x-api-key", c.apiKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, &TransportError{Err: fmt.Errorf("do request: %w", err)}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, &TransportError{Err: fmt.Errorf("read body: %w", err)}
	}

	if resp.StatusCode >= 400 {
		return nil, classifyHTTPSMSError(resp.StatusCode, body)
	}

	var result struct {
		Data WorkspaceStats `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, httpStatusErrorf(http.StatusBadGateway,
			"unreadable response (body=%s): %v", summarise(body), err)
	}
	return &result.Data, nil
}

// WebhookTestPayload represents one inbound webhook payload for testing.
type WebhookTestPayload struct {
	MessageID   string    `json:"message_id"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	Content     string    `json:"content"`
	WorkspaceID string    `json:"workspace_id"`
	ReceivedAt  time.Time `json:"received_at"`
}

// GetWebhookTest fetches recent inbound webhook payloads for testing.
// GET /v1/webhook/test?limit=N
func (c *HTTPSMSClient) GetWebhookTest(ctx context.Context, limit int) ([]WebhookTestPayload, error) {
	if limit <= 0 {
		limit = 10
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/webhook/test", nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	q := req.URL.Query()
	q.Set("limit", fmt.Sprintf("%d", limit))
	req.URL.RawQuery = q.Encode()
	req.Header.Set("x-api-key", c.apiKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, &TransportError{Err: fmt.Errorf("do request: %w", err)}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, &TransportError{Err: fmt.Errorf("read body: %w", err)}
	}

	if resp.StatusCode >= 400 {
		return nil, classifyHTTPSMSError(resp.StatusCode, body)
	}

	var result struct {
		Data []WebhookTestPayload `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, httpStatusErrorf(http.StatusBadGateway,
			"unreadable response (body=%s): %v", summarise(body), err)
	}
	return result.Data, nil
}
