package importer

import (
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// The template is advertised as "fill this in and send it back", so the example
// rows it ships must survive a real parse, not just a header sniff. Otherwise
// the file the operator is told to trust is rejected on upload.
func TestTemplateExampleRowsActuallyParse(t *testing.T) {
	for _, format := range []services.TemplateFormat{services.FormatCSV, services.FormatXLSX} {
		t.Run(string(format), func(t *testing.T) {
			data, _, err := services.ProductTemplate(format)
			if err != nil {
				t.Fatal(err)
			}
			payload := string(data)
			if format == services.FormatXLSX {
				payload, err = services.ReadSpreadsheet(data)
				if err != nil {
					t.Fatalf("ReadSpreadsheet: %v", err)
				}
			}

			if !LooksLikeMedicines(HeaderOf(payload)) {
				t.Fatal("template not recognised as products")
			}

			res, err := Medicines(payload)
			if err != nil {
				t.Fatalf("Medicines: %v", err)
			}
			if len(res.Rejected) > 0 {
				t.Errorf("example rows were rejected: %+v", res.Rejected)
			}
			// header + note row are skipped, so both example rows must arrive.
			if len(res.Rows) != len(services.ProductTemplateExamples) {
				t.Fatalf("parsed %d products, want %d", len(res.Rows), len(services.ProductTemplateExamples))
			}
			m := res.Rows[0]
			t.Logf("%s | brand=%q generic=%q strength=%q form=%q price=%v stock=%d",
				m.Name, m.Brand, m.GenericName, m.Strength, m.DosageForm, m.Price, m.StockQty)
			if m.Name == "" || m.DosageForm == "" || m.Price <= 0 {
				t.Errorf("example row lost data: %+v", m)
			}
		})
	}
}

func TestContactTemplateExampleRowsParse(t *testing.T) {
	data, _, err := services.ContactTemplate(services.FormatCSV)
	if err != nil {
		t.Fatal(err)
	}
	payload := string(data)
	if !LooksLikeBuyers(HeaderOf(payload)) {
		t.Fatal("template not recognised as contacts")
	}
	res, err := Buyers(payload)
	if err != nil {
		t.Fatalf("Buyers: %v", err)
	}
	if len(res.Rejected) > 0 {
		t.Errorf("example rows were rejected: %+v", res.Rejected)
	}
	if len(res.Rows) != len(services.ContactTemplateExamples) {
		t.Fatalf("parsed %d buyers, want %d", len(res.Rows), len(services.ContactTemplateExamples))
	}
	t.Logf("%s / %s / opt_in=%v", res.Rows[0].Phone, res.Rows[0].Name, res.Rows[0].OptIn)
}
