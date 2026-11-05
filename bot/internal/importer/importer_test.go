package importer

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestNormalizePhone(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"0919812445", "+251919812445", false},
		{"251919812445", "+251919812445", false},
		{"+251919812445", "+251919812445", false},
		{"0919 812 445", "+251919812445", false},
		{"0919-812-445", "+251919812445", false},
		{"+251991847904", "+251991847904", false},
		{"", "", true},
		{"abc", "", true},
		{"123", "", true},
	}

	for _, tc := range cases {
		got, err := NormalizePhone(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizePhone(%q) should have failed", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizePhone(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizePhone(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The real 1.csv uses quoted, multi-line content. A line-splitting parser
// mangles it; RFC 4180 parsing must not.
func TestMedicinesHandlesQuotedMultilineContent(t *testing.T) {
	csv := "name,category,unit,price,stock,expiry,notes\n" +
		"VICRYL,\"Suture,\nbox\",box,430,100,2025-12-31,\"multi\nline note\"\n"

	res, err := Medicines(csv)
	if err != nil {
		t.Fatalf("Medicines: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("got %d rows, want 1 (rejected: %v)", len(res.Rows), res.Rejected)
	}
	m := res.Rows[0]
	if m.Name != "VICRYL" {
		t.Errorf("name = %q", m.Name)
	}
	if m.Category != "Suture,\nbox" {
		t.Errorf("category = %q, want the embedded newline preserved", m.Category)
	}
	if m.Notes != "multi\nline note" {
		t.Errorf("notes = %q, want the embedded newline preserved", m.Notes)
	}
	if m.Price != 430 || m.StockQty != 100 {
		t.Errorf("price/stock = %v/%d", m.Price, m.StockQty)
	}
}

func TestMedicinesRejectsBadRowsWithoutDroppingGoodOnes(t *testing.T) {
	csv := "name,category,unit,price,stock,expiry,notes\n" +
		"GOOD,Cat,box,100,5,2025-12-31,\n" +
		",Cat,box,100,5,2025-12-31,missing name\n" +
		"BADPRICE,Cat,box,abc,5,2025-12-31,\n" +
		"BADSTOCK,Cat,box,100,-1,2025-12-31,\n" +
		"BADDATE,Cat,box,100,5,31-12-2025,\n"

	res, err := Medicines(csv)
	if err != nil {
		t.Fatalf("Medicines: %v", err)
	}
	// Only GOOD is fully valid; the rest each carry one unusable field and must
	// be skipped whole rather than imported with a zeroed price.
	if len(res.Rows) != 1 {
		t.Fatalf("expected only the 1 valid row, got %d (%v)", len(res.Rows), res.Rows)
	}
	if res.Rows[0].Name != "GOOD" {
		t.Fatalf("surviving row = %q, want GOOD", res.Rows[0].Name)
	}
	if len(res.Rejected) != 4 {
		t.Fatalf("expected 4 rejected rows, got %d: %v", len(res.Rejected), res.Rejected)
	}
	for _, r := range res.Rejected {
		if r.Row < 2 || r.Row > 6 {
			t.Errorf("rejected row number %d is not a real line number", r.Row)
		}
	}
}

// The required column is what distinguishes the two formats. Requiring an exact
// header match instead would have meant that adding any column to a format
// rejected every file already in circulation.
func TestMedicinesRequiresTheNameColumn(t *testing.T) {
	// Contact headers must not be accepted as medicines: that mix-up is the bug
	// that wrote catalogue rows into the buyers table.
	_, err := Medicines("phone_number,name,region,tags,opt_in\n0919812445,Bob,Addis,,true\n")
	if err == nil {
		t.Fatal("a contact CSV must not parse as medicines")
	}
	// The message must explain which format the file actually looks like, since
	// it has a "name" column and would otherwise satisfy the product header.
	if !strings.Contains(err.Error(), "contact list") {
		t.Errorf("error %q should say the file looks like a contact list", err)
	}
}

// A minimal product file with only "name" is valid: requiring a catalogue
// column would reject a legitimate sparse export.
func TestMedicinesAcceptsANameOnlyFile(t *testing.T) {
	res, err := Medicines("name\nParacetamol 500mg\nAmoxicillin 500mg\n")
	if err != nil {
		t.Fatalf("a name-only catalogue was rejected: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(res.Rows))
	}
}

// A contact list must not parse as products even when it carries extra columns,
// which is the mix-up that once wrote catalogue rows into the buyers table.
func TestBuyersRejectsAProductCatalogue(t *testing.T) {
	_, err := Buyers("name,price,stock\nParacetamol,12.50,300\n")
	if err == nil {
		t.Fatal("a product catalogue must not parse as contacts")
	}
	if !strings.Contains(err.Error(), "product catalogue") {
		t.Errorf("error %q should say the file looks like a product catalogue", err)
	}
}

// A file written against the original 7-column format must still import after
// the format grew: suppliers have catalogues in circulation and they cannot all
// be asked to re-export.
func TestMedicinesAcceptsTheOriginalSevenColumnFormat(t *testing.T) {
	csv := "name,category,unit,price,stock,expiry,notes\n" +
		"Paracetamol 500mg,Analgesic,box,12.50,300,2027-01-01,Original format\n"

	res, err := Medicines(csv)
	if err != nil {
		t.Fatalf("a file in the original format was rejected: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	if res.Rows[0].Name != "Paracetamol 500mg" || res.Rows[0].StockQty != 300 {
		t.Errorf("row = %+v", res.Rows[0])
	}
	// The new fields are simply empty.
	if res.Rows[0].Strength != "" {
		t.Errorf("strength should be empty when the column is absent, got %q", res.Rows[0].Strength)
	}
}

// Unknown columns are ignored rather than rejected.
func TestMedicinesIgnoresUnknownColumns(t *testing.T) {
	csv := "name,price,stock,internal_ref,warehouse_bin\n" +
		"Paracetamol,12.50,300,X99,B12\n"

	res, err := Medicines(csv)
	if err != nil {
		t.Fatalf("unknown columns should be ignored, got %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
}

// The full pharmaceutical format parses, including the fields that distinguish
// one strength from another.
func TestMedicinesAcceptsTheFullPharmaceuticalFormat(t *testing.T) {
	csv := "name,brand,generic_name,strength,dosage_form,manufacturer,pack_size,price,stock\n" +
		"Panadol 500mg,Panadol,Paracetamol,500mg,tablet,GSK,24,12.50,300\n"

	res, err := Medicines(csv)
	if err != nil {
		t.Fatalf("the full format was rejected: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	m := res.Rows[0]
	if m.Brand != "Panadol" || m.GenericName != "Paracetamol" || m.Strength != "500mg" ||
		m.DosageForm != "tablet" || m.Manufacturer != "GSK" || m.PackSize != "24" {
		t.Errorf("pharmaceutical fields did not parse: %+v", m)
	}
}

func TestBuyersDeduplicatesAndNormalises(t *testing.T) {
	csv := "phone_number,name,region,tags,opt_in\n" +
		"0919812445,Adulis,Addis Ababa,pharmacy;wholesale,true\n" +
		"+251919812445,Duplicate Form,,,,true\n" +
		"0919111111,No Opt In,Jimma,,false\n"

	res, err := Buyers(csv)
	if err != nil {
		t.Fatalf("Buyers: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("got %d rows, want 2 (rejected: %v)", len(res.Rows), res.Rejected)
	}
	if res.Rows[0].Phone != "+251919812445" {
		t.Errorf("phone = %q, want normalised E.164", res.Rows[0].Phone)
	}
	if len(res.Rows[0].Tags) != 2 || res.Rows[0].Tags[0] != "pharmacy" {
		t.Errorf("tags = %v, want two entries", res.Rows[0].Tags)
	}
	if res.Rows[1].OptIn {
		t.Error("opt_in=false must be preserved so the sender can exclude them")
	}
	if !res.Rows[0].OptIn {
		t.Error("opt_in=true must be preserved")
	}
}

func TestBuyersDefaultsToOptedInWhenColumnEmpty(t *testing.T) {
	res, err := Buyers("phone_number,name,region,tags,opt_in\n0919812445,Adulis,Addis,,\n")
	if err != nil {
		t.Fatalf("Buyers: %v", err)
	}
	if !res.Rows[0].OptIn {
		t.Error("an empty opt_in should default to true")
	}
}

func TestReadTableRejectsEmptyFile(t *testing.T) {
	if _, err := Medicines(""); err == nil {
		t.Fatal("an empty file should be rejected")
	}
}

// The header signature decides which table an upload lands in, so it must not
// confuse a catalogue for a contact list.
func TestHeaderDetection(t *testing.T) {
	if !LooksLikeMedicines([]string{"name", "category", "unit", "price", "stock", "expiry", "notes"}) {
		t.Error("medicine header not detected")
	}
	if LooksLikeMedicines([]string{"phone_number", "name", "region", "tags", "opt_in"}) {
		t.Error("contact header wrongly detected as medicines")
	}
}

func TestSummaryReportsRejections(t *testing.T) {
	res := &Result[services.Buyer]{
		Rows:     make([]services.Buyer, 3),
		Rejected: []RowError{{Row: 4, Field: "phone_number", Value: "abc", Msg: "unrecognised"}},
	}
	out := Summary("contacts", res)
	if !strings.Contains(out, "3") || !strings.Contains(out, "1 rows skipped") {
		t.Errorf("summary should report counts, got: %s", out)
	}
	if !strings.Contains(out, "phone_number") {
		t.Errorf("summary should name the failing column, got: %s", out)
	}
}

// Equipment rows are identified by equipment_name, and packaging and bulk
// columns are parsed alongside the medicine fields.
func TestMedicinesParsesEquipmentAndPackaging(t *testing.T) {
	csv := "number,generic_name,equipment_name,brand,dosage_form,strength,equipment_info,expiry,manufactured_country,price,bulk_price,bulk_min_qty,units_per_box,boxes_per_carton\n" +
		"1,Paracetamol,,Panadol,tablet,500mg,,2027-06-30,India,12.50,110.00,20,20,10\n" +
		"2,,Digital thermometer,AccuMed,,,Non-contact infrared,2029-12-31,China,850,780,10,1,20\n"

	res, err := Medicines(csv)
	if err != nil {
		t.Fatalf("Medicines: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("got %d rows (%v)", len(res.Rows), res.Rejected)
	}

	medicine := res.Rows[0]
	if medicine.ProductType != services.ProductTypeMedicine {
		t.Errorf("row 1 type = %q", medicine.ProductType)
	}
	if medicine.Name != "Paracetamol 500mg" {
		t.Errorf("row 1 name = %q", medicine.Name)
	}
	if medicine.BulkPrice != 110 || medicine.BulkMinQty != 20 ||
		medicine.UnitsPerBox != 20 || medicine.BoxesPerCarton != 10 {
		t.Errorf("row 1 packaging = %+v", medicine)
	}
	if medicine.OriginCountry != "India" {
		t.Errorf("row 1 origin = %q", medicine.OriginCountry)
	}

	equipment := res.Rows[1]
	if equipment.ProductType != services.ProductTypeEquipment {
		t.Errorf("row 2 type = %q, want equipment", equipment.ProductType)
	}
	if equipment.Name != "Digital thermometer" {
		t.Errorf("row 2 name = %q", equipment.Name)
	}
	if equipment.EquipmentInfo != "Non-contact infrared" || equipment.OriginCountry != "China" {
		t.Errorf("row 2 equipment fields = %+v", equipment)
	}
}

// An explicit product_type wins over inference, including on a medicine row
// that happens to carry an equipment name.
func TestMedicinesHonoursExplicitProductType(t *testing.T) {
	csv := "product_type,generic_name,equipment_name,price\n" +
		"equipment,Paracetamol,Thermometer,100\n" +
		"medicine,Paracetamol,Thermometer,100\n" +
		"general,Paracetamol,Thermometer,100\n"

	res, err := Medicines(csv)
	if err != nil {
		t.Fatalf("Medicines: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("got %d rows (%v)", len(res.Rows), res.Rejected)
	}
	if res.Rows[0].ProductType != services.ProductTypeEquipment {
		t.Errorf("row 1 type = %q", res.Rows[0].ProductType)
	}
	if res.Rows[1].ProductType != services.ProductTypeMedicine {
		t.Errorf("row 2 type = %q", res.Rows[1].ProductType)
	}
	if res.Rows[2].ProductType != services.ProductTypeGeneral {
		t.Errorf("row 3 type = %q", res.Rows[2].ProductType)
	}
}

// A row with only an equipment name is a catalogue row, not a contact list.
func TestLooksLikeMedicinesAcceptsEquipment(t *testing.T) {
	header := []string{"equipment_name", "equipment_info", "price", "units_per_box"}
	if !LooksLikeMedicines(header) {
		t.Error("an equipment catalogue was not recognised as products")
	}
}

func TestMedicinesRecordsSuppliedFields(t *testing.T) {
	res, err := Medicines("generic_name,price\nParacetamol,12.50\n")
	if err != nil {
		t.Fatalf("Medicines: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("got %d rows (%v)", len(res.Rows), res.Rejected)
	}
	fields := res.Rows[0].Fields
	if !fields["generic_name"] || !fields["price"] {
		t.Errorf("supplied fields = %v, want generic_name and price", fields)
	}
	if fields["name"] || fields["stock_qty"] || fields["category"] {
		t.Errorf("omitted fields were marked supplied: %v", fields)
	}
}

func TestMedicinesMarksExplicitNameOnly(t *testing.T) {
	res, err := Medicines("name,generic_name,price\n,Paracetamol,12.50\n")
	if err != nil {
		t.Fatalf("Medicines: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("got %d rows (%v)", len(res.Rows), res.Rejected)
	}
	if res.Rows[0].Fields["name"] {
		t.Error("a blank name cell must not be marked supplied")
	}

	res, err = Medicines("name,generic_name,price\nCustom name,Paracetamol,12.50\n")
	if err != nil {
		t.Fatalf("Medicines: %v", err)
	}
	if !res.Rows[0].Fields["name"] {
		t.Error("an explicit name must be marked supplied")
	}
}

func TestPartialProductHeadersAreDetected(t *testing.T) {
	for _, header := range [][]string{
		{"name", "category"},
		{"name", "notes"},
		{"generic_name", "price"},
		{"name", "product_type"},
	} {
		if !LooksLikeMedicines(header) {
			t.Errorf("partial product header %v was not detected", header)
		}
	}
	if LooksLikeMedicines([]string{"phone_number", "name", "region", "tags", "opt_in"}) {
		t.Error("a contact header must not be detected as products")
	}
	if LooksLikeBuyers([]string{"name", "category"}) {
		t.Error("a product header must not be detected as contacts")
	}
}
