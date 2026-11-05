package services

import (
	"encoding/csv"
	"strings"
	"testing"
)

// The template is the operator's only specification of the format. If a column
// here is not one the importer reads, the file downloads cleanly and is
// silently rejected on upload, which reads as the bot being broken.
// The two templates must stay distinguishable, because the whole safety of the
// import path rests on the header telling them apart. A column leaking from one
// into the other would make both files ambiguous.
// A product needs an identity but not one specific column: a medicine has a
// generic name, equipment has an equipment name. No column may claim to be
// unconditionally required, and the notes must say which columns carry identity.
func TestTemplateNotesNameTheRequiredColumn(t *testing.T) {
	for _, c := range ProductTemplateColumns {
		if strings.Contains(c.Note, "REQUIRED") {
			t.Errorf("product column %q claims to be required; identity is per row", c.Name)
		}
	}
	var notes strings.Builder
	for _, c := range ProductTemplateColumns {
		notes.WriteString(c.Note + "\n")
	}
	for _, want := range []string{"generic_name", "equipment_name"} {
		if !strings.Contains(notes.String(), want) {
			t.Errorf("template notes do not explain %q", want)
		}
	}

	var required []string
	for _, c := range ContactTemplateColumns {
		if strings.Contains(c.Note, "REQUIRED") {
			required = append(required, c.Name)
		}
	}
	if len(required) != 1 || required[0] != "phone_number" {
		t.Errorf("contact template marks %v as required, want exactly [phone_number]", required)
	}
}

// The example rows exist so the operator can upload the file unchanged as a
// smoke test. That only works if the examples actually satisfy the importer's
// per-row validation.
func TestProductTemplateExamplesParse(t *testing.T) {
	data, _, err := ProductTemplate(FormatCSV)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatalf("parse template: %v", err)
	}
	// Header plus examples only. A notes row under the header would be parsed
	// as data on upload and rejected, so the template must not have one.
	if len(rows) != 1+len(ProductTemplateExamples) {
		t.Fatalf("got %d rows, want header + %d examples and nothing else", len(rows), len(ProductTemplateExamples))
	}

	for i, row := range rows[1:] {
		if len(row) != len(ProductTemplateColumns) {
			t.Errorf("example row %d has %d cells, want %d", i+1, len(row), len(ProductTemplateColumns))
		}
		if row[1] == "" && row[3] == "" && row[4] == "" {
			t.Errorf("example row %d has no name, generic name or equipment name, so the importer would reject it", i+1)
		}
	}
}

func TestTemplateFormatRejectsUnknown(t *testing.T) {
	if _, _, err := ProductTemplate(TemplateFormat("pdf")); err == nil {
		t.Error("an unsupported format must be rejected rather than producing an empty file")
	}
}
