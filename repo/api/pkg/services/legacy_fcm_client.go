package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"firebase.google.com/go/messaging"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/palantir/stacktrace"
)

type legacyFCMRequest struct {
	To      string            `json:"to"`
	Data    map[string]string `json:"data,omitempty"`
	Android *legacyAndroid    `json:"android,omitempty"`
}

type legacyAndroid struct {
	Priority string `json:"priority,omitempty"`
	TTL      string `json:"ttl,omitempty"`
}

type legacyFCMResponse struct {
	MulticastID  int64                    `json:"multicast_id"`
	Success      int                      `json:"success"`
	Failure      int                      `json:"failure"`
	CanonicalIDs int                      `json:"canonical_ids"`
	Results      []legacyFCMResult        `json:"results"`
}

type legacyFCMResult struct {
	MessageID string `json:"message_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

type LegacyFCMClient struct {
	httpClient *http.Client
	serverKey  string
	endpoint   string
	logger     telemetry.Logger
}

func NewLegacyFCMClient(httpClient *http.Client, serverKey string, logger telemetry.Logger) *LegacyFCMClient {
	return &LegacyFCMClient{
		httpClient: httpClient,
		serverKey:  serverKey,
		endpoint:   "https://fcm.googleapis.com/fcm/send",
		logger:     logger,
	}
}

func (c *LegacyFCMClient) Send(ctx context.Context, message *messaging.Message) (string, error) {
	req := &legacyFCMRequest{
		To:   message.Token,
		Data: message.Data,
	}

	if message.Android != nil {
		a := &legacyAndroid{Priority: message.Android.Priority}
		if message.Android.TTL != nil {
			a.TTL = fmt.Sprintf("%ds", *message.Android.TTL)
		}
		req.Android = a
	}

	body, err := json.Marshal(req)
	if err != nil {
		return "", stacktrace.Propagate(err, "cannot marshal legacy FCM request")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", stacktrace.Propagate(err, "cannot create HTTP request for legacy FCM")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "key="+c.serverKey)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return "", stacktrace.Propagate(err, fmt.Sprintf("cannot send FCM to [%s]", c.endpoint))
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", stacktrace.Propagate(err, "cannot read legacy FCM response body")
	}

	if resp.StatusCode != http.StatusOK {
		return "", stacktrace.NewError("legacy FCM returned status %d: %s", resp.StatusCode, string(respBody))
	}

	var result legacyFCMResponse
	if err = json.Unmarshal(respBody, &result); err != nil {
		return "", stacktrace.Propagate(err, "cannot decode legacy FCM response")
	}

	if result.Success == 0 && len(result.Results) > 0 && result.Results[0].Error != "" {
		return "", stacktrace.NewError("legacy FCM send failed: %s", result.Results[0].Error)
	}

	if len(result.Results) > 0 && result.Results[0].MessageID != "" {
		c.logger.Info(fmt.Sprintf("legacy FCM sent successfully: %s", result.Results[0].MessageID))
		return result.Results[0].MessageID, nil
	}

	c.logger.Info("legacy FCM sent successfully (no message_id in response)")
	return "", nil
}
