package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"
)

const (
	bulkCSVJSONLimit   = 4 << 20
	bulkCSVExportLimit = 50 << 20
)

// BulkCSVAPIError is a non-success response from the contact-library API.
type BulkCSVAPIError struct {
	StatusCode int
	Message    string
	Fields     map[string][]string
}

func (e *BulkCSVAPIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.StatusCode == http.StatusConflict {
		return "the CSV file changed; reload and try again"
	}
	return fmt.Sprintf("contacts API returned HTTP %d", e.StatusCode)
}

// BulkCSVSummary is the contact-library summary.
type BulkCSVSummary struct {
	Files               []BulkCSVFileSummary `json:"files"`
	Total               int                  `json:"total"`
	TotalContacts       int                  `json:"total_contacts"`
	TotalUniqueContacts int64                `json:"total_unique_contacts"`
	TotalInvalid        int                  `json:"total_invalid"`
}

type BulkCSVFileSummary struct {
	ID                      string     `json:"id"`
	Name                    string     `json:"name"`
	OriginalFilename        string     `json:"original_filename"`
	Status                  string     `json:"status"`
	RowCount                int        `json:"row_count"`
	ValidCount              int        `json:"valid_count"`
	InvalidCount            int        `json:"invalid_count"`
	UniqueCount             int        `json:"unique_count"`
	DuplicateCount          int        `json:"duplicate_count"`
	CrossFileDuplicateCount int        `json:"cross_file_duplicate_count"`
	ContentOverrideCount    int        `json:"content_override_count"`
	HasContent              bool       `json:"has_content"`
	ContactColumn           string     `json:"contact_column"`
	ContentColumn           string     `json:"content_column"`
	DefaultSender           string     `json:"default_sender"`
	ContentPreview          string     `json:"content_preview"`
	LastSentAt              *time.Time `json:"last_sent_at,omitempty"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

type BulkCSVContactLocation struct {
	FileID   string `json:"id"`
	Name     string `json:"name"`
	Position int    `json:"position"`
}

type BulkCSVContactPresent struct {
	PhoneNumber string                   `json:"phone_number"`
	Files       []BulkCSVContactLocation `json:"files"`
}

type BulkCSVInvalidNumber struct {
	Value  string `json:"value"`
	Reason string `json:"reason"`
}

type BulkCSVCheck struct {
	InputCount          int                     `json:"input_count"`
	ValidCount          int                     `json:"valid_count"`
	InvalidCount        int                     `json:"invalid_count"`
	DuplicateInputCount int                     `json:"duplicate_input_count"`
	Present             []BulkCSVContactPresent `json:"present"`
	Missing             []string                `json:"missing"`
	Invalid             []BulkCSVInvalidNumber  `json:"invalid"`
}

type BulkCSVAddRowsResult struct {
	File       *BulkCSVFile `json:"file"`
	AddedCount int          `json:"added_count"`
}

type BulkCSVFile struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	OriginalFilename string     `json:"original_filename"`
	DefaultSender    string     `json:"default_sender"`
	DefaultContent   string     `json:"default_content"`
	Status           string     `json:"status"`
	Revision         uint       `json:"revision"`
	RowCount         int        `json:"row_count"`
	ValidCount       int        `json:"valid_count"`
	InvalidCount     int        `json:"invalid_count"`
	SourceHeaders    []string   `json:"source_headers"`
	LastSentAt       *time.Time `json:"last_sent_at,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type BulkCSVList struct {
	Files []BulkCSVFile `json:"files"`
	Total int64         `json:"total"`
}

type BulkCSVSend struct {
	ID               string     `json:"id"`
	FileID           string     `json:"file_id"`
	UserID           string     `json:"user_id"`
	Status           string     `json:"status"`
	PauseReason      string     `json:"pause_reason,omitempty"`
	PausedAt         *time.Time `json:"paused_at,omitempty"`
	LastProgressAt   *time.Time `json:"last_progress_at,omitempty"`
	PausedNotifiedAt *time.Time `json:"paused_notified_at,omitempty"`
	ConsecutiveFailures int     `json:"consecutive_failures"`
	Remaining        int        `json:"remaining"`
	Queued           int        `json:"queued"`
	Scheduled        int        `json:"scheduled"`
	Failed           int        `json:"failed"`
	Sent             int        `json:"sent"`
	Delivered        int        `json:"delivered"`
	Expired          int        `json:"expired"`
	Cancelled        int        `json:"cancelled"`
	Total            int        `json:"total"`
	CreatedAt        time.Time  `json:"created_at"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
}

type BulkCSVResumeResult struct {
	Send      *BulkCSVSend `json:"send"`
	Remaining int          `json:"remaining"`
	Requeued  int          `json:"requeued"`
}

// BulkCSVClient talks to the saved CSV library API.
type BulkCSVClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	long    *http.Client
}

func NewBulkCSVClient(baseURL, apiKey string) *BulkCSVClient {
	return &BulkCSVClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  &http.Client{Timeout: 30 * time.Second},
		long:    &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *BulkCSVClient) Summary(ctx context.Context) (*BulkCSVSummary, error) {
	var out BulkCSVSummary
	if err := c.doJSON(ctx, c.client, http.MethodGet, "/v1/bulk-csv-files/summary", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *BulkCSVClient) CheckContacts(ctx context.Context, numbers []string) (*BulkCSVCheck, error) {
	var out BulkCSVCheck
	payload := map[string]any{"phone_numbers": numbers}
	if err := c.doJSON(ctx, c.client, http.MethodPost, "/v1/bulk-csv-files/contacts/check", payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *BulkCSVClient) AddRows(ctx context.Context, fileID string, numbers []string, revision uint, maxRows int) (*BulkCSVAddRowsResult, error) {
	var out BulkCSVAddRowsResult
	payload := map[string]any{
		"phone_numbers": numbers,
		"revision":      revision,
		"max_rows":      maxRows,
	}
	path := "/v1/bulk-csv-files/" + fileID + "/rows/bulk"
	if err := c.doJSON(ctx, c.client, http.MethodPost, path, payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *BulkCSVClient) List(ctx context.Context, limit, offset int) (*BulkCSVList, error) {
	var out BulkCSVList
	path := fmt.Sprintf("/v1/bulk-csv-files?limit=%d&offset=%d", limit, offset)
	if err := c.doJSON(ctx, c.client, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *BulkCSVClient) Export(ctx context.Context, fileID string) ([]byte, string, error) {
	req, err := c.request(ctx, http.MethodGet, "/v1/bulk-csv-files/"+fileID+"/export", nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.long.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("contacts export: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", decodeBulkCSVError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, bulkCSVExportLimit+1))
	if err != nil {
		return nil, "", fmt.Errorf("read contacts export: %w", err)
	}
	if len(data) > bulkCSVExportLimit {
		return nil, "", fmt.Errorf("contacts export is larger than %d bytes", bulkCSVExportLimit)
	}
	return data, exportFilename(resp.Header.Get("Content-Disposition")), nil
}

func (c *BulkCSVClient) Import(ctx context.Context, filename, name, sender, content string, csv []byte) (*BulkCSVFile, error) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", fmt.Sprintf(`form-data; name="document"; filename="%s"`, filename))
	partHeader.Set("Content-Type", "text/csv")
	part, err := writer.CreatePart(partHeader)
	if err != nil {
		return nil, fmt.Errorf("build contacts import: %w", err)
	}
	if _, err = part.Write(csv); err != nil {
		return nil, fmt.Errorf("build contacts import: %w", err)
	}
	_ = writer.WriteField("name", name)
	_ = writer.WriteField("default_sender", sender)
	_ = writer.WriteField("default_content", content)
	if err = writer.Close(); err != nil {
		return nil, fmt.Errorf("build contacts import: %w", err)
	}

	req, err := c.request(ctx, http.MethodPost, "/v1/bulk-csv-files", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	var out BulkCSVFile
	if err = c.do(req, c.long, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *BulkCSVClient) doJSON(ctx context.Context, client *http.Client, method, path string, payload any, out any) error {
	return c.doJSONWithKey(ctx, client, method, path, payload, out, c.apiKey)
}

func (c *BulkCSVClient) doJSONWithKey(ctx context.Context, client *http.Client, method, path string, payload any, out any, apiKey string) error {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := c.requestWithKey(ctx, method, path, body, apiKey)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.do(req, client, out)
}

// ResumeSendAs resumes a paused bulk send using the provided API key instead
// of the client's default key. This enforces workspace isolation.
func (c *BulkCSVClient) ResumeSendAs(ctx context.Context, apiKey, sendID string) (*BulkCSVResumeResult, error) {
	var out BulkCSVResumeResult
	path := "/v1/bulk-csv-sends/" + sendID + "/resume"
	if err := c.doJSONWithKey(ctx, c.client, http.MethodPost, path, nil, &out, apiKey); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *BulkCSVClient) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	return c.requestWithKey(ctx, method, path, body, c.apiKey)
}

func (c *BulkCSVClient) requestWithKey(ctx context.Context, method, path string, body io.Reader, apiKey string) (*http.Request, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("contacts service is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, fmt.Errorf("build contacts request: %w", err)
	}
	req.Header.Set("x-api-key", strings.TrimSpace(apiKey))
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func (c *BulkCSVClient) do(req *http.Request, client *http.Client, out any) error {
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contacts API: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeBulkCSVError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, bulkCSVJSONLimit+1))
	if err != nil {
		return fmt.Errorf("read contacts response: %w", err)
	}
	if len(data) > bulkCSVJSONLimit {
		return fmt.Errorf("contacts response is larger than %d bytes", bulkCSVJSONLimit)
	}
	var envelope struct {
		Status  string          `json:"status"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err = json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("decode contacts response: %w", err)
	}
	if envelope.Status != "" && envelope.Status != "success" {
		return &BulkCSVAPIError{StatusCode: resp.StatusCode, Message: envelope.Message}
	}
	if out == nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return nil
	}
	if err = json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("decode contacts response data: %w", err)
	}
	return nil
}

func decodeBulkCSVError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, bulkCSVJSONLimit))
	var envelope struct {
		Message string              `json:"message"`
		Data    map[string][]string `json:"data"`
	}
	_ = json.Unmarshal(data, &envelope)
	message := strings.TrimSpace(envelope.Message)
	if message == "" {
		message = strings.TrimSpace(string(data))
	}
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	return &BulkCSVAPIError{StatusCode: resp.StatusCode, Message: message, Fields: envelope.Data}
}

func exportFilename(disposition string) string {
	if disposition == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(disposition)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(params["filename"])
}
