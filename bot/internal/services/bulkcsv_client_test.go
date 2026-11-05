package services

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBulkCSVClientCheckContactsUsesPathHeaderAndEnvelope(t *testing.T) {
	var gotPath, gotKey string
	var gotPayload map[string][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","message":"checked","data":{"input_count":1,"valid_count":1,"invalid_count":0,"duplicate_input_count":0,"present":[],"missing":["+251911234567"],"invalid":[]}}`))
	}))
	defer server.Close()

	client := NewBulkCSVClient(server.URL, "secret-key")
	result, err := client.CheckContacts(context.Background(), []string{"+251911234567"})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/bulk-csv-files/contacts/check" {
		t.Errorf("path = %q", gotPath)
	}
	if gotKey != "secret-key" {
		t.Errorf("x-api-key = %q", gotKey)
	}
	if len(gotPayload["phone_numbers"]) != 1 || gotPayload["phone_numbers"][0] != "+251911234567" {
		t.Errorf("payload = %#v", gotPayload)
	}
	if len(result.Missing) != 1 || result.Missing[0] != "+251911234567" {
		t.Errorf("missing = %#v", result.Missing)
	}
}

func TestBulkCSVClientDecodesValidationErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"status":"error","message":"validation errors while appending recipients","data":{"rows":["Row 2: invalid"]}}`))
	}))
	defer server.Close()

	client := NewBulkCSVClient(server.URL, "key")
	_, err := client.AddRows(context.Background(), "file-id", []string{"+251911234567"}, 1, 250)
	if err == nil {
		t.Fatal("expected an error")
	}
	apiErr, ok := err.(*BulkCSVAPIError)
	if !ok {
		t.Fatalf("error = %T, want *BulkCSVAPIError", err)
	}
	if apiErr.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("status = %d", apiErr.StatusCode)
	}
	if !strings.Contains(apiErr.Message, "validation") || len(apiErr.Fields["rows"]) != 1 {
		t.Errorf("error = %#v", apiErr)
	}
}

func TestBulkCSVClientExportReadsFilename(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="October contacts.csv"`)
		_, _ = w.Write([]byte("FromPhoneNumber,ToPhoneNumber,Content\n"))
	}))
	defer server.Close()

	client := NewBulkCSVClient(server.URL, "key")
	data, filename, err := client.Export(context.Background(), "file-id")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "FromPhoneNumber,ToPhoneNumber,Content\n" {
		t.Errorf("data = %q", data)
	}
	if filename != "October contacts.csv" {
		t.Errorf("filename = %q", filename)
	}
}
