package importer

import (
	"encoding/csv"
	"errors"
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// The downloadable template is the operator's only specification of the format.
// If a column in it is not one this package reads, the file downloads cleanly
// and is rejected on upload, which reads as the bot being broken.
//
// These tests live here rather than beside the template because they assert the
// contract this package owns: importer cannot import services' test files
// without a cycle, and more importantly the question being asked is "does the
// importer accept the template", which is this package's responsibility.

func TestProductTemplateIsAccepted(t *testing.T) {
	for _, format := range []services.TemplateFormat{services.FormatCSV, services.FormatXLSX} {
		t.Run(string(format), func(t *testing.T) {
			data, name, err := services.ProductTemplate(format)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if !strings.HasSuffix(name, "."+string(format)) {
				t.Errorf("filename %q does not carry the format", name)
			}

			payload, err := templateCSV(data, format)
			if err != nil {
				t.Fatalf("read template: %v", err)
			}
			header := HeaderOf(payload)
			if !LooksLikeMedicines(header) {
				t.Errorf("LooksLikeMedicines rejected the product template. Columns: %v",
					services.TemplateColumnNames(services.ProductTemplateColumns))
			}
		})
	}
}

func TestContactTemplateIsAccepted(t *testing.T) {
	for _, format := range []services.TemplateFormat{services.FormatCSV, services.FormatXLSX} {
		t.Run(string(format), func(t *testing.T) {
			data, _, err := services.ContactTemplate(format)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			payload, err := templateCSV(data, format)
			if err != nil {
				t.Fatalf("read template: %v", err)
			}
			header := HeaderOf(payload)
			if !LooksLikeBuyers(header) {
				t.Errorf("LooksLikeBuyers rejected the contact template. Columns: %v",
					services.TemplateColumnNames(services.ContactTemplateColumns))
			}
		})
	}
}

// Telling a product file from a contact file by its header is the whole basis of
// the import path's safety: sending a contact list to the product importer once
// wrote catalogue rows into the buyers table. A column leaking from one
// template into the other would make both files ambiguous and reopen that.
func TestTemplatesRemainDistinguishable(t *testing.T) {
	product := services.TemplateColumnNames(services.ProductTemplateColumns)
	contact := services.TemplateColumnNames(services.ContactTemplateColumns)

	// "name" is shared, so each file needs a column the other definitively
	// lacks. phone_number is contact-only; price is product-only.
	if contains(product, "phone_number") {
		t.Error("the product template carries a contact-only column, so the importer would refuse it")
	}
	if contains(contact, "price") {
		t.Error("the contact template carries a product-only column, so the importer would refuse it")
	}
	if !LooksLikeMedicines(product) {
		t.Error("the product template header is not recognised as products")
	}
	if !LooksLikeBuyers(contact) {
		t.Error("the contact template header is not recognised as contacts")
	}
}

// Every column the template advertises must be a column the parser actually
// reads. A typo in a header name is otherwise invisible: the file uploads, the
// column is silently ignored, and the operator's data is quietly lost.
func TestTemplateColumnsAreAllRead(t *testing.T) {
	read := map[string]bool{
		// products
		"number": true, "name": true, "product_type": true, "brand": true,
		"generic_name": true, "equipment_name": true, "equipment_info": true,
		"strength": true, "dosage_form": true, "manufacturer": true,
		"pack_size": true, "rx_required": true, "category": true, "unit": true,
		"price":      true,
		"bulk_price": true, "bulk_min_qty": true, "units_per_box": true,
		"boxes_per_carton": true, "manufactured_country": true, "stock": true,
		"expiry": true, "notes": true,
		// contacts
		"phone_number": true, "company_name": true, "region": true,
		"tags": true, "tier": true,
	}

	for _, c := range services.ProductTemplateColumns {
		if !read[c.Name] {
			t.Errorf("product template advertises %q, which the parser does not read", c.Name)
		}
	}
	for _, c := range services.ContactTemplateColumns {
		if !read[c.Name] {
			t.Errorf("contact template advertises %q, which the parser does not read", c.Name)
		}
	}
}

// templateHeader extracts the header line from either encoding.
//
// The workbook goes through services.ReadSpreadsheet, the exact call the upload
// path makes, rather than a second reader: verifying the workbook by a different
// code path than the one that consumes it would prove nothing about what an
// operator actually uploads.
func templateCSV(data []byte, format services.TemplateFormat) (string, error) {
	payload := string(data)
	if format == services.FormatXLSX {
		converted, err := services.ReadSpreadsheet(data)
		if err != nil {
			return "", err
		}
		payload = converted
	}
	rows, err := csv.NewReader(strings.NewReader(payload)).ReadAll()
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", errors.New("template had no rows")
	}
	return payload, nil
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
