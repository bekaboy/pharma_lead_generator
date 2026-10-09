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
type SMSSendRequest struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Content   string `json:"content"`
	Encrypted bool   `json:"encrypted,omitempty"`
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
func (c *HTTPSMSClient) SendSMS(ctx context.Context, to, content string) (*SMSSendResponse, error) {
	return c.send(ctx, SMSSendRequest{From: c.from, To: to, Content: content})
}

func (c *HTTPSMSClient) send(ctx context.Context, payload SMSSendRequest) (*SMSSendResponse, error) {
	if payload.From == "" {
		return nil, fmt.Errorf("no sender number configured: set HTTPSMS_FROM to a phone number registered with the API")
	}
	if len(payload.Content) > 2048 {
		return nil, fmt.Errorf("message is %d characters, the API allows at most 2048", len(payload.Content))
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
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("api returned %d: %s", resp.StatusCode, summarise(body))
	}

	var result SMSSendResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal (body=%s): %w", summarise(body), err)
	}
	return &result, nil
}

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
