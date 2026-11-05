package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// The wizard asks ten questions and an operator is answering them on a phone.
// Silently accepting a malformed value would push the failure to the database
// CHECK constraint, where the message names a column rather than the question
// that produced it.
func TestValidateSetupField(t *testing.T) {
	field := func(key string) setupField {
		for _, f := range companySetupFields {
			if f.key == key {
				return f
			}
		}
		t.Fatalf("no such field %q", key)
		return setupField{}
	}

	bad := []struct {
		key, value, wantErr string
	}{
		{"org_type", "retailer", "choose"},
		{"org_type", "", "choose"},
		{"name", "", "cannot be empty"},
		{"tin_number", strings.Repeat("9", 41), "too long"},
		{"phone", "call me maybe", ""}, // free text, accepted
	}
	for _, tc := range bad {
		err := validateSetupField(field(tc.key), tc.value)
		if tc.wantErr == "" {
			if err != nil {
				t.Errorf("%s=%q: unexpected error %v", tc.key, tc.value, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s=%q: got %v, want error containing %q", tc.key, tc.value, err, tc.wantErr)
		}
	}

	good := []struct{ key, value string }{
		{"org_type", "wholesale"},
		{"org_type", "Import"},
		{"tin_number", "1234567890"},
		{"phone", "+251911234567"},
		{"address", "Bole Sub City"},
	}
	for _, tc := range good {
		if err := validateSetupField(field(tc.key), tc.value); err != nil {
			t.Errorf("%s=%q: unexpected error %v", tc.key, tc.value, err)
		}
	}
}

// Dosage form is CHECK-constrained in the database, so the wizard must reject a
// bad value before the write rather than surfacing a constraint error.
func TestValidateProductFieldDosageForm(t *testing.T) {
	f := productCreateFields[4]
	if f.key != "dosage_form" {
		t.Fatalf("field 4 is %q, expected dosage_form", f.key)
	}

	got, err := validateProductField(f, "Tablet")
	if err != nil {
		t.Fatalf("case-insensitive match failed: %v", err)
	}
	if got != "tablet" {
		t.Errorf("got %q, want normalised %q", got, "tablet")
	}

	if _, err := validateProductField(f, "pill"); err == nil {
		t.Error("an invalid dosage form must be rejected")
	} else if !strings.Contains(err.Error(), "tablet") {
		t.Errorf("error should list the valid options, got %q", err)
	}
}

func TestValidateProductFieldNumbers(t *testing.T) {
	var price, stock productField
	for _, f := range productCreateFields {
		switch f.key {
		case "price":
			price = f
		case "stock":
			stock = f
		}
	}

	if _, err := validateProductField(price, "12.50"); err != nil {
		t.Errorf("price: %v", err)
	}
	if _, err := validateProductField(price, "ETB 12.50"); err != nil {
		t.Errorf("price with currency prefix: %v", err)
	}
	if _, err := validateProductField(price, "free"); err == nil {
		t.Error("a non-numeric price must be rejected")
	}
	if _, err := validateProductField(stock, "300"); err != nil {
		t.Errorf("stock: %v", err)
	}
	if _, err := validateProductField(stock, "lots"); err == nil {
		t.Error("a non-numeric stock must be rejected")
	}
}

// Every field list must line up with a column the database actually has, or the
// wizard happily collects an answer that UpdateCompanyProfile then refuses.
func TestCompanySetupFieldsAreEditable(t *testing.T) {
	editable := map[string]bool{}
	for _, name := range services.EditableCompanyFields() {
		editable[name] = true
	}
	for _, f := range companySetupFields {
		if f.key == "license_media" {
			// A pseudo-field: it is answered with a file, not a column write.
			continue
		}
		if !editable[f.key] {
			t.Errorf("company field %q is not in EditableCompanyFields; UpdateCompanyProfile would reject it", f.key)
		}
	}
}

// An answer must never be stored as "skip"; the wizard records a skip as an
// empty string so a later re-run does not resurrect a stale "-" as a value.
func TestIsSkipToken(t *testing.T) {
	for _, s := range []string{"-", "skip", "SKIP", " none ", "N/A", "na", "later", "-  "} {
		if !isSkipToken(s) {
			t.Errorf("%q should be a skip", s)
		}
	}
	for _, s := range []string{"", "Addis Ababa", "none of the above", "skipthis"} {
		if isSkipToken(s) {
			t.Errorf("%q should not be a skip", s)
		}
	}
}
