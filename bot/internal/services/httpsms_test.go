package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// The API exposes POST /v1/messages/send and authenticates with x-api-key.
// This pins both, because getting either wrong makes every send fail silently.
func TestSendSMSUsesCorrectPathAndHeader(t *testing.T) {
	var gotPath, gotAuth, gotKey, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		gotAuth = r.Header.Get("Authorization")
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		gotBody = string(buf)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"abc","status":"queued","to":"+251700000000","from":"+251700000001"}`))
	}))
	defer srv.Close()

	c := NewHTTPSMSClient(srv.URL, "secret-key", "+251700000001")
	res, err := c.SendSMS(context.Background(), "+251700000000", "hello", "cm:test:1")
	if err != nil {
		t.Fatalf("SendSMS: %v", err)
	}

	if gotPath != "/v1/messages/send" {
		t.Errorf("path = %q, want /v1/messages/send", gotPath)
	}
	if gotKey != "secret-key" {
		t.Errorf("x-api-key = %q, want secret-key", gotKey)
	}
	if gotAuth != "" {
		t.Errorf("Authorization must not be sent, got %q", gotAuth)
	}
	for _, want := range []string{`"to":"+251700000000"`, `"content":"hello"`, `"from":"+251700000001"`} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("body %s missing %s", gotBody, want)
		}
	}
	if res.Status != "queued" {
		t.Errorf("status = %q, want queued", res.Status)
	}
}

// A missing sender must fail fast with a clear message instead of posting a
// request the API will reject as unprocessable.
func TestSendSMSRequiresFrom(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	c := NewHTTPSMSClient(srv.URL, "k", "")
	if _, err := c.SendSMS(context.Background(), "+251700000000", "hi", ""); err == nil {
		t.Fatal("expected an error when HTTPSMS_FROM is unset")
	}
	if called {
		t.Error("must not hit the API without a sender number")
	}
}

// The API caps content at 2048 characters.
func TestSendSMSRejectsOversizedContent(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	c := NewHTTPSMSClient(srv.URL, "k", "+251700000001")
	long := strings.Repeat("a", 2049)
	if _, err := c.SendSMS(context.Background(), "+251700000000", long, ""); err == nil {
		t.Fatal("expected an error for oversized content")
	}
	if called {
		t.Error("must not hit the API with oversized content")
	}
}

// Bulk send must wait for every goroutine: an earlier version returned as soon
// as the semaphore drained, losing results.
func TestSendBulkSMSWaitsForAll(t *testing.T) {
	var done int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&done, 1)
		w.Write([]byte(`{"id":"x","status":"queued"}`))
	}))
	defer srv.Close()

	c := NewHTTPSMSClient(srv.URL, "k", "+251700000001")
	msgs := make([]SMSSendRequest, 12)
	for i := range msgs {
		msgs[i] = SMSSendRequest{To: "+251700000000", Content: "m"}
	}

	res, err := c.SendBulkSMS(context.Background(), msgs)
	if err != nil {
		t.Fatalf("SendBulkSMS: %v", err)
	}
	if len(res) != len(msgs) {
		t.Fatalf("got %d results, want %d", len(res), len(msgs))
	}
	if int(atomic.LoadInt32(&done)) != len(msgs) {
		t.Fatalf("only %d of %d requests completed before returning", done, len(msgs))
	}
}

// API errors must surface with the status code and a readable body, otherwise
// failures are impossible to diagnose from the bot.
func TestSendSMSReportsAPIErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer srv.Close()

	c := NewHTTPSMSClient(srv.URL, "bad", "+251700000001")
	_, err := c.SendSMS(context.Background(), "+251700000000", "hi", "")
	if err == nil {
		t.Fatal("expected an error for 401")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error %q should mention the status code", err)
	}
}
