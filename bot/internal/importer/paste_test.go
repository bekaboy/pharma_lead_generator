package importer

import (
	"strings"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

const (
	block5 = `5. Amyn 250 Capsule (Amoxicillin 250 mg capsule)
💰370 Birr
📦 150 pk
⏰ 05/2029`

	block6 = `6. CLAV-AMYN LS 156.25 mg/5ml (Co-amoxiclav oral susp)
📦CTN size: 100 btl
⏰ 05/2028
💰200 birr`

	block7 = `7. CLAV-AMYN DUO 312.5 mg/5ml (Co-amoxiclav oral susp)
📦CTN size: 100 btl
⏰ 05/2028
💰300 birr`
)

func TestParsePastedProductsSuppliedBlocks(t *testing.T) {
	res, err := ParsePastedProducts(block5 + "\n\n" + block6 + "\n\n" + block7)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 3 || len(res.Rejected) != 0 {
		t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
	}

	expiry5 := time.Date(2029, 5, 31, 0, 0, 0, 0, time.UTC)
	expiry6 := time.Date(2028, 5, 31, 0, 0, 0, 0, time.UTC)
	want := []struct {
		raw        string
		name       string
		brand      string
		generic    string
		strength   string
		form       string
		price      float64
		pack       string
		expiry     time.Time
		productTyp string
	}{
		{block5, "Amyn 250 Capsule (Amoxicillin 250 mg capsule)", "Amyn", "Amoxicillin", "250 mg", "capsule", 370, "150 pk", expiry5, services.ProductTypeMedicine},
		{block6, "CLAV-AMYN LS 156.25 mg/5ml (Co-amoxiclav oral susp)", "CLAV-AMYN", "Co-amoxiclav", "156.25 mg/5ml", "suspension", 200, "CTN size: 100 btl", expiry6, services.ProductTypeMedicine},
		{block7, "CLAV-AMYN DUO 312.5 mg/5ml (Co-amoxiclav oral susp)", "CLAV-AMYN", "Co-amoxiclav", "312.5 mg/5ml", "suspension", 300, "CTN size: 100 btl", expiry6, services.ProductTypeMedicine},
	}
	for i, w := range want {
		got := res.Rows[i]
		if got.Product.RawText != w.raw {
			t.Errorf("row %d raw text:\n got %q\nwant %q", i+1, got.Product.RawText, w.raw)
		}
		if got.Product.Name != w.name {
			t.Errorf("row %d name = %q, want %q", i+1, got.Product.Name, w.name)
		}
		if got.Product.Brand != w.brand {
			t.Errorf("row %d brand = %q, want %q", i+1, got.Product.Brand, w.brand)
		}
		if got.Product.GenericName != w.generic {
			t.Errorf("row %d generic = %q, want %q", i+1, got.Product.GenericName, w.generic)
		}
		if got.Product.Strength != w.strength {
			t.Errorf("row %d strength = %q, want %q", i+1, got.Product.Strength, w.strength)
		}
		if got.Product.DosageForm != w.form {
			t.Errorf("row %d form = %q, want %q", i+1, got.Product.DosageForm, w.form)
		}
		if got.Product.Price != w.price {
			t.Errorf("row %d price = %v, want %v", i+1, got.Product.Price, w.price)
		}
		if got.Product.PackSize != w.pack {
			t.Errorf("row %d pack = %q, want %q", i+1, got.Product.PackSize, w.pack)
		}
		if got.Product.ExpiryDate == nil || !got.Product.ExpiryDate.Equal(w.expiry) {
			t.Errorf("row %d expiry = %v, want %v", i+1, got.Product.ExpiryDate, w.expiry)
		}
		if got.Product.ProductType != w.productTyp {
			t.Errorf("row %d type = %q, want %q", i+1, got.Product.ProductType, w.productTyp)
		}
		for _, field := range []string{"name", "brand", "generic_name", "strength", "dosage_form", "price", "pack_size", "expiry_date", "product_type"} {
			if !got.Fields[field] {
				t.Errorf("row %d did not mark field %q as parsed", i+1, field)
			}
		}
	}
}

func TestParsePastedProductsSplitsUnseparatedNumberedBlocks(t *testing.T) {
	res, err := ParsePastedProducts("1. Amyn 250 mg tablet\nPrice: 10\n2. Brufen 400 mg tablet\nPrice: 20")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("rows=%d, want 2; rejected=%v", len(res.Rows), res.Rejected)
	}
	if res.Rows[0].Product.Name != "Amyn 250 mg tablet" || res.Rows[1].Product.Name != "Brufen 400 mg tablet" {
		t.Errorf("names = %q / %q", res.Rows[0].Product.Name, res.Rows[1].Product.Name)
	}
}

func TestParsePastedProductsSplitsBlankSeparatedUnnumberedBlocks(t *testing.T) {
	res, err := ParsePastedProducts("Amyn 250 mg tablet\nPrice: 10\n\nBrufen 400 mg tablet\nPrice: 20")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("rows=%d, want 2; rejected=%v", len(res.Rows), res.Rejected)
	}
}

func TestParseSingleUnnumberedBlock(t *testing.T) {
	res, err := ParsePastedProducts("Amyn 250 mg tablet\nPrice: 10")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0].Product.Name != "Amyn 250 mg tablet" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestParsePreambleWarning(t *testing.T) {
	res, err := ParsePastedProducts("Here are the products:\n\n1. Amyn 250 mg tablet\nPrice: 10")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("rows=%d, want 1; rejected=%v", len(res.Rows), res.Rejected)
	}
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0].Msg, "before the first product") {
		t.Errorf("expected a preamble warning, got %v", res.Warnings)
	}
}

func TestParseDuplicateNamesRejected(t *testing.T) {
	res, err := ParsePastedProducts("1. Amyn 250 mg tablet\nPrice: 10\n\n2.  amyn 250 mg tablet\nPrice: 20")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 1 || len(res.Rejected) != 1 {
		t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
	}
	if !strings.Contains(res.Rejected[0].Msg, "duplicate") {
		t.Errorf("unexpected rejection: %v", res.Rejected[0])
	}
}

func TestParseMissingNameRejected(t *testing.T) {
	res, err := ParsePastedProducts("Price: 10\nExpiry: 05/2029")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 0 || len(res.Rejected) != 1 {
		t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
	}
}

func TestParseOversizedBlockRejected(t *testing.T) {
	res, err := ParsePastedProducts("1. " + strings.Repeat("x", maxPasteBlockChars))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 0 || len(res.Rejected) != 1 {
		t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
	}
	if !strings.Contains(res.Rejected[0].Msg, "too long") {
		t.Errorf("unexpected rejection: %v", res.Rejected[0])
	}
}

func TestParseCRLFNormalisesRawText(t *testing.T) {
	res, err := ParsePastedProducts("1. Amyn 250 mg tablet\r\nPrice: 10\r\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
	}
	if got := res.Rows[0].Product.RawText; got != "1. Amyn 250 mg tablet\nPrice: 10" {
		t.Errorf("raw = %q", got)
	}
}

func TestParseExpiryShapes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"05/2029", "2029-05-31"},
		{"2029-05", "2029-05-31"},
		{"2029-05-15", "2029-05-15"},
		{"03/2029–05/2029", "2029-03-31"},
		{"03/2029 to 05/2029", "2029-03-31"},
	}
	for _, tc := range cases {
		got, err := services.ParseExpiry(tc.in)
		if err != nil {
			t.Errorf("ParseExpiry(%q): %v", tc.in, err)
			continue
		}
		if got.Format("2006-01-02") != tc.want {
			t.Errorf("ParseExpiry(%q) = %s, want %s", tc.in, got.Format("2006-01-02"), tc.want)
		}
	}
}

func TestParseBirrEtbPrice(t *testing.T) {
	cases := map[string]float64{
		"Price: 370":       370,
		"💰370 Birr":        370,
		"ETB 1,200":        1200,
		"370.00":           370,
		"💰200 birr":        200,
		"Price: ETB 45.50": 45.5,
	}
	for line, want := range cases {
		res, err := ParsePastedProducts("1. Amyn 250 mg tablet\n" + line)
		if err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		if len(res.Rows) != 1 || res.Rows[0].Product.Price != want {
			t.Errorf("%q: price = %v, want %v (rejected=%v)", line, res.Rows[0].Product.Price, want, res.Rejected)
		}
	}
}

func TestParseCTNStaysInPackSize(t *testing.T) {
	res, err := ParsePastedProducts("1. Amyn 250 mg tablet\n📦CTN size: 100 btl\nUnits per box: 10\nBoxes per carton: 5")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
	}
	p := res.Rows[0].Product
	if p.PackSize != "CTN size: 100 btl" {
		t.Errorf("pack = %q", p.PackSize)
	}
	if p.UnitsPerBox != 10 || p.BoxesPerCarton != 5 {
		t.Errorf("units/boxes = %d/%d", p.UnitsPerBox, p.BoxesPerCarton)
	}
}

func TestParseEquipmentModelSpec(t *testing.T) {
	parsed, err := ParseProductBlock("Scanner\nModel/Spec: Handheld")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Product.EquipmentInfo != "Handheld" {
		t.Errorf("equipment info = %q", parsed.Product.EquipmentInfo)
	}
	if !parsed.Fields["equipment_info"] {
		t.Error("equipment_info should be marked present")
	}
	if parsed.Product.ProductType != services.ProductTypeEquipment {
		t.Errorf("type = %q, want equipment", parsed.Product.ProductType)
	}
}

func TestParseTypeInference(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"medicine", "Amyn 250 mg tablet", services.ProductTypeMedicine},
		{"equipment", "Digital thermometer", services.ProductTypeEquipment},
		{"general", "Surgical gloves", services.ProductTypeGeneral},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ParsePastedProducts("1. " + tc.body)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(res.Rows) != 1 {
				t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
			}
			if got := res.Rows[0].Product.ProductType; got != tc.want {
				t.Errorf("type = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseInvalidOptionalFieldsWarnWithoutRejecting(t *testing.T) {
	res, err := ParsePastedProducts("1. Amyn 250 mg tablet\nPrice: -5\nExpiry: 13/2029")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Rows) != 1 || len(res.Rejected) != 0 {
		t.Fatalf("rows=%d rejected=%v", len(res.Rows), res.Rejected)
	}
	if len(res.Warnings) != 2 {
		t.Fatalf("warnings=%v, want 2", res.Warnings)
	}
	if res.Rows[0].Product.Price != 0 || res.Rows[0].Product.ExpiryDate != nil {
		t.Errorf("invalid optional fields should remain unset: %+v", res.Rows[0].Product)
	}
	if res.Rows[0].Fields["price"] || res.Rows[0].Fields["expiry_date"] {
		t.Errorf("invalid fields must not be marked as parsed: %v", res.Rows[0].Fields)
	}
}

func TestParseExplicitClearFields(t *testing.T) {
	block := `Amyn 250 mg tablet (Amoxicillin 250 mg capsule)
Brand: -
Generic: -
Strength: -
Form: -
Manufacturer: -
Pack: -
Expiry: -
Origin: -
Price: -
Stock: -
Units per box: -
Boxes per carton: -
Type: -
Notes: -`
	parsed, err := ParseProductBlock(block)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	p := parsed.Product
	if p.Brand != "" || p.GenericName != "" || p.Strength != "" || p.DosageForm != "" ||
		p.Manufacturer != "" || p.PackSize != "" || p.OriginCountry != "" ||
		p.Notes != "" || p.Price != 0 || p.StockQty != 0 ||
		p.UnitsPerBox != 0 || p.BoxesPerCarton != 0 || p.ExpiryDate != nil {
		t.Errorf("cleared fields still set: %+v", p)
	}
	if p.ProductType != services.ProductTypeGeneral {
		t.Errorf("type = %q, want general", p.ProductType)
	}
	for _, key := range []string{
		"brand", "generic_name", "strength", "dosage_form", "manufacturer",
		"pack_size", "expiry_date", "origin_country", "price", "stock_qty",
		"units_per_box", "boxes_per_carton", "product_type", "notes",
	} {
		if !parsed.Fields[key] {
			t.Errorf("field %q was not marked as explicitly cleared", key)
		}
	}
}

func TestParseZeroNumericFieldsAreMarked(t *testing.T) {
	parsed, err := ParseProductBlock("Amyn 250 mg tablet\nStock: 0\nUnits per box: 0\nBoxes per carton: 0")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, key := range []string{"stock_qty", "units_per_box", "boxes_per_carton"} {
		if !parsed.Fields[key] {
			t.Errorf("field %q should be marked for an explicit zero", key)
		}
	}
}
