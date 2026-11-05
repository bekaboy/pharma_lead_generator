package handlers

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestParseContactTextExtractsNumbers(t *testing.T) {
	got := parseContactText("Call +251 911 234 567, 0911223344; +1 (555) 010-9999\nnot-a-number")
	want := []string{"+251 911 234 567", "0911223344", "+1 (555) 010-9999", "not-a-number"}
	if len(got) != len(want) {
		t.Fatalf("numbers = %#v, want %#v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Errorf("numbers[%d] = %q, want %q", index, got[index], want[index])
		}
	}
}

func TestContactNumbersFromCSVUsesPhoneHeader(t *testing.T) {
	data := []byte("name,Phone Number,content\nAlice,+251911234567,hello\nBob,0911223344,hi\n")
	got, err := contactNumbersFromCSV(data)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"+251911234567", "0911223344"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("numbers = %#v, want %#v", got, want)
	}
}

func TestContactNumbersFromCSVDetectsUnnamedPhoneColumn(t *testing.T) {
	data := []byte("Name,Number\nAlice,+251911234567\nBob,0911223344\n")
	got, err := contactNumbersFromCSV(data)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"+251911234567", "0911223344"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("numbers = %#v, want %#v", got, want)
	}
}

func TestContactNumbersFromCSVAcceptsHeaderlessPhone(t *testing.T) {
	got, err := contactNumbersFromCSV([]byte("+251911234567\n0911223344\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "+251911234567" {
		t.Errorf("numbers = %#v", got)
	}
}

func TestContactsTargetsAndSource(t *testing.T) {
	old := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	newer := old.Add(time.Hour)
	files := []services.BulkCSVFile{
		{ID: "full", RowCount: 250, DefaultSender: "+1", DefaultContent: "full", UpdatedAt: old},
		{ID: "usable", RowCount: 10, DefaultSender: "+2", DefaultContent: "usable", UpdatedAt: newer},
		{ID: "empty", RowCount: 5, DefaultSender: "+3", DefaultContent: "", UpdatedAt: newer.Add(time.Hour)},
	}
	targets := contactsTargets(files)
	if len(targets) != 2 || targets[0].ID != "usable" || targets[1].ID != "empty" {
		t.Errorf("targets = %#v", targets)
	}
	source := contactsSource(files)
	if source == nil || source.ID != "usable" {
		t.Errorf("source = %#v, want usable", source)
	}
}

func TestUniqueZipNameAvoidsCollisions(t *testing.T) {
	used := map[string]int{}
	first := uniqueZipName(used, "Contacts.csv")
	second := uniqueZipName(used, "Contacts.csv")
	third := uniqueZipName(used, "contacts.csv")
	if first != "Contacts.csv" || second != "Contacts-2.csv" || third != "contacts-3.csv" {
		t.Errorf("names = %q, %q, %q", first, second, third)
	}
}

func TestBuildContactsZIPIncludesPerFileAndCombinedExports(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="contacts.csv"`)
		_, _ = io.WriteString(w, "FromPhoneNumber,ToPhoneNumber,Content\n+1,+251911234567,hello\n")
	}))
	defer server.Close()

	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	h := &AdminHandler{bulkCSV: services.NewBulkCSVClient(server.URL, "key")}
	summary := &services.BulkCSVSummary{
		Total:         2,
		TotalContacts: 2,
		TotalInvalid:  0,
		Files: []services.BulkCSVFileSummary{
			{ID: "f1", Name: "First", OriginalFilename: "contacts.csv", RowCount: 1, UpdatedAt: now},
			{ID: "f2", Name: "Second", OriginalFilename: "contacts.csv", RowCount: 1, UpdatedAt: now},
		},
	}
	data, err := h.buildContactsZIP(t.Context(), "", summary)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, file := range reader.File {
		names[file.Name] = true
	}
	for _, want := range []string{"contacts.csv", "contacts-2.csv", "summary.csv", "all-contacts.csv"} {
		if !names[want] {
			t.Errorf("zip is missing %q; has %v", want, names)
		}
	}

	all := readZipFile(t, reader, "all-contacts.csv")
	if !strings.Contains(all, "First,+1,+251911234567,hello") || !strings.Contains(all, "Second,+1,+251911234567,hello") {
		t.Errorf("all-contacts.csv = %q", all)
	}
	summaryCSV := readZipFile(t, reader, "summary.csv")
	if !strings.Contains(summaryCSV, "First") || !strings.Contains(summaryCSV, "Second") {
		t.Errorf("summary.csv = %q", summaryCSV)
	}
}

func TestExportContactFilename(t *testing.T) {
	if got := exportContactFilename("", "1234567890abcdef"); got != "contacts-12345678.csv" {
		t.Errorf("empty filename = %q", got)
	}
	if got := exportContactFilename("October.csv", "id"); got != "October.csv" {
		t.Errorf("csv filename = %q", got)
	}
	if got := exportContactFilename("October.txt", "id"); got != "October.txt.csv" {
		t.Errorf("other filename = %q", got)
	}
}

func readZipFile(t *testing.T, reader *zip.Reader, name string) string {
	t.Helper()
	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		data, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	t.Fatalf("zip is missing %q", name)
	return ""
}
