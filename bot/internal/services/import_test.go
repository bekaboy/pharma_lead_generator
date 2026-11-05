package services

import (
	"testing"
)

// The staged payload has made a round trip through JSON, so every value arrives
// as float64, string or bool regardless of the column's real type. These
// coercions are total: a value that cannot be read becomes the zero value, so one
// unreadable cell does not abort four hundred good rows.

func TestStringOf(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, ""},
		{"", ""},
		{"  padded  ", "padded"},
		{float64(12.5), "12.5"},
		{true, "true"},
	}
	for _, tc := range cases {
		if got := stringOf(tc.in); got != tc.want {
			t.Errorf("stringOf(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A price stored as a string in the spreadsheet and as a float in the database
// must compare equal, or every row reads as a change and a re-upload rewrites
// the whole catalogue.
func TestEqualNumberAcrossTypes(t *testing.T) {
	cases := []struct {
		a, b any
		want bool
	}{
		{float64(12.5), float64(12.5), true},
		{float64(100), float64(100), true},
		{"12.5", float64(12.5), true},
		{float64(300), "300", true},
		{float64(12.5), float64(12.6), false},
		{float64(100), float64(101), false},
		// An absent value is NOT treated as zero. A spreadsheet that omits the
		// column is not asserting "this costs nothing", and silently accepting
		// that would zero out a real price across the catalogue.
		{nil, float64(0), false},
		{nil, nil, true},
	}
	for _, tc := range cases {
		if got := equalNumber(tc.a, tc.b); got != tc.want {
			t.Errorf("equalNumber(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// A spreadsheet cell holds one delimited string where the table holds an array,
// so a re-import must not report every contact as changed.
func TestNormaliseForCompareUnifiesTagShapes(t *testing.T) {
	fromDB := []string{"pharmacy", "wholesale"}
	fromCell := "pharmacy;wholesale"
	other := "pharmacy;retail"

	if !jsonEqual(fromDB, fromCell) {
		t.Error("a tag list and its delimited form should compare equal")
	}
	if jsonEqual(fromDB, other) {
		t.Error("genuinely different tag sets must not compare equal")
	}
	if !jsonEqual([]any{"a", "b"}, "a|b") {
		t.Error("a decoded array and a delimited string should compare equal")
	}
}

// Whitespace in a spreadsheet cell must not read as a change, or every
// re-import rewrites the catalogue.
func TestProductPayloadEqualIgnoresPadding(t *testing.T) {
	stored := productPayload(Medicine{Name: "Paracetamol 500mg", Price: 12.5, StockQty: 300, Brand: "Panadol"})
	incoming := productPayload(Medicine{Name: "  Paracetamol 500mg  ", Price: 12.5, StockQty: 300, Brand: " Panadol "})

	if !productPayloadEqual(stored, incoming) {
		t.Error("padding should not read as a change")
	}

	changed := productPayload(Medicine{Name: "Paracetamol 500mg", Price: 12.6, StockQty: 300, Brand: "Panadol"})
	if productPayloadEqual(stored, changed) {
		t.Error("a price change must be detected")
	}
}

func TestProductPayloadEqualRawTextRules(t *testing.T) {
	stored := productPayload(Medicine{Name: "Amyn 250 Capsule", RawText: "5. Amyn 250 Capsule"})

	fromCSV := productPayload(Medicine{Name: "Amyn 250 Capsule"})
	if !productPayloadEqual(stored, fromCSV) {
		t.Error("empty incoming raw text must not read as a change")
	}

	newPaste := productPayload(Medicine{Name: "Amyn 250 Capsule", RawText: "6. Amyn 250 Capsule"})
	if productPayloadEqual(stored, newPaste) {
		t.Error("different pasted raw text must read as a change")
	}

	samePaste := productPayload(Medicine{Name: "Amyn 250 Capsule", RawText: "5. Amyn 250 Capsule"})
	if !productPayloadEqual(stored, samePaste) {
		t.Error("identical pasted raw text must compare equal")
	}

	emptyStored := productPayload(Medicine{Name: "Amyn 250 Capsule"})
	if productPayloadEqual(emptyStored, newPaste) {
		t.Error("a paste must add raw text to a product that had none")
	}

	padded := productPayload(Medicine{Name: "Amyn 250 Capsule", RawText: " 5. Amyn 250 Capsule "})
	if productPayloadEqual(stored, padded) {
		t.Error("raw text differences must compare exactly, including outer spaces")
	}
	whitespaceOnly := productPayload(Medicine{Name: "Amyn 250 Capsule", RawText: "   "})
	if !productPayloadEqual(stored, whitespaceOnly) {
		t.Error("whitespace-only incoming raw text must not read as a change")
	}
}

func TestRawStringOfPreservesPadding(t *testing.T) {
	if got := rawStringOf("  5. Amyn  "); got != "  5. Amyn  " {
		t.Fatalf("rawStringOf trimmed the block: %q", got)
	}
}

func TestProductPayloadEqualDetectsFieldChanges(t *testing.T) {
	base := productPayload(Medicine{Name: "Panadol", Price: 12.5, StockQty: 300,
		Strength: "500mg", DosageForm: "tablet"})

	for _, tc := range []struct {
		name  string
		alter func(*Medicine)
	}{
		{"strength", func(m *Medicine) { m.Strength = "125mg" }},
		{"form", func(m *Medicine) { m.DosageForm = "syrup" }},
		{"stock", func(m *Medicine) { m.StockQty = 0 }},
		{"price", func(m *Medicine) { m.Price = 99 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m Medicine
			_ = decodeProductPayload(base, &m)
			tc.alter(&m)
			if productPayloadEqual(base, productPayload(m)) {
				t.Errorf("a change to %s was not detected", tc.name)
			}
		})
	}
}

// decodeProductPayload is a test helper that rebuilds a Medicine from a payload.
func decodeProductPayload(p map[string]any, out *Medicine) error {
	out.Name = stringOf(p["name"])
	out.Brand = stringOf(p["brand"])
	out.GenericName = stringOf(p["generic_name"])
	out.Strength = stringOf(p["strength"])
	out.DosageForm = stringOf(p["dosage_form"])
	out.Manufacturer = stringOf(p["manufacturer"])
	out.PackSize = stringOf(p["pack_size"])
	out.Category = stringOf(p["category"])
	out.Unit = stringOf(p["unit"])
	out.Notes = stringOf(p["notes"])
	out.Price = floatOf(p["price"])
	out.StockQty = intOf(p["stock_qty"])
	out.RxRequired = boolOf(p["rx_required"])
	if d := dateOf(p["expiry_date"]); d != nil {
		out.ExpiryDate = d
	}
	return nil
}

// A date the file supplies in a different format than the canonical one must
// still compare equal, or every row with a date reads as a change.
func TestDateCoercion(t *testing.T) {
	if got := dateOf("2027-01-01"); got == nil {
		t.Error("a YYYY-MM-DD date should parse")
	}
	if got := dateOf("2027-01-01T10:00:00Z"); got == nil {
		t.Error("an RFC3339 date should parse")
	}
	if got := dateOf(""); got != nil {
		t.Error("an absent date should be nil, not the zero time")
	}
	// 0001-01-01 is a real date and must not be produced by a parse failure,
	// which would then be stored as a genuine expiry.
	if got := dateOf("not a date"); got != nil {
		t.Errorf("an unparseable date must be nil, got %v", got)
	}
	if got := dateOf("not a date"); got != nil && got.Year() == 1 {
		t.Error("a parse failure must not yield the zero time")
	}
}

func TestTagsCoercion(t *testing.T) {
	cases := []struct {
		in   any
		want []string
	}{
		{nil, []string{}},
		{"pharmacy;retail", []string{"pharmacy", "retail"}},
		{"pharmacy, retail", []string{"pharmacy", "retail"}},
		{[]string{"a", " b "}, []string{"a", "b"}},
		{[]any{"x"}, []string{"x"}},
		{"", []string{}},
	}
	for _, tc := range cases {
		got := tagsOf(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("tagsOf(%v) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("tagsOf(%v) = %v, want %v", tc.in, got, tc.want)
				break
			}
		}
	}
}

func TestNormalizeShortIDForContactKeys(t *testing.T) {
	// Contact keys must normalise the same way whether they come from a file
	// ("0919812445" style, already normalised by the importer) or the database.
	for _, in := range []string{"+251911000001", " 251911000001", "+251911000001 "} {
		if got := NormalizeShortID(in); got == "" {
			t.Errorf("NormalizeShortID(%q) produced an empty key", in)
		}
	}
}

func TestCSVQuoteEscapesEverything(t *testing.T) {
	// Every cell is quoted unconditionally, so a name containing a comma, a
	// newline or a quote survives the round trip through the CSV reader.
	cases := []struct{ in, want string }{
		{"plain", `"plain"`},
		{`a,b`, `"a,b"`},
		{`say "hi"`, `"say ""hi"""`},
		{"line1\nline2", "\"line1\nline2\""},
		{"", `""`},
	}
	for _, tc := range cases {
		if got := csvQuote(tc.in); got != tc.want {
			t.Errorf("csvQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsSpreadsheet(t *testing.T) {
	for _, name := range []string{"c.xlsx", "C.XLSX", " catalogue.xlsx "} {
		if !IsSpreadsheet(name) {
			t.Errorf("IsSpreadsheet(%q) = false", name)
		}
	}
	for _, name := range []string{"c.csv", "c.xls", "c.txt", "c"} {
		if IsSpreadsheet(name) {
			t.Errorf("IsSpreadsheet(%q) = true", name)
		}
	}
}

func TestProductPayloadEqualComparesOnlySuppliedFields(t *testing.T) {
	stored := productPayload(Medicine{
		Name: "Paracetamol 500mg", GenericName: "Paracetamol", Price: 12.5,
		StockQty: 300, Category: "Analgesics", Manufacturer: "GSK",
	})
	partial := productPayload(Medicine{
		Name: "Paracetamol 500mg", GenericName: "Paracetamol", Price: 12.5,
		Fields: map[string]bool{"generic_name": true, "price": true},
	})
	if !productPayloadEqual(stored, partial) {
		t.Error("a partial payload should ignore fields it did not supply")
	}

	changed := productPayload(Medicine{
		Name: "Paracetamol 500mg", GenericName: "Paracetamol", Price: 13,
		Fields: map[string]bool{"generic_name": true, "price": true},
	})
	if productPayloadEqual(stored, changed) {
		t.Error("a supplied price change must be detected")
	}

	blankStock := productPayload(Medicine{
		Name: "Paracetamol 500mg", GenericName: "Paracetamol", Price: 12.5,
		StockQty: 0, Fields: map[string]bool{"stock_qty": true},
	})
	if productPayloadEqual(stored, blankStock) {
		t.Error("a supplied blank stock cell must read as a change to zero")
	}
}

func TestProductPayloadCarriesSuppliedFields(t *testing.T) {
	payload := productPayload(Medicine{
		Name: "Paracetamol", Fields: map[string]bool{"generic_name": true, "price": true},
	})
	fields := suppliedProductFields(payload)
	if !fields["generic_name"] || !fields["price"] {
		t.Fatalf("payload fields = %v", fields)
	}
	if fields["stock_qty"] {
		t.Fatalf("payload marked an omitted field as supplied: %v", fields)
	}

	legacy := productPayload(Medicine{Name: "Paracetamol"})
	if suppliedProductFields(legacy) != nil {
		t.Fatal("a payload without fields must remain a legacy full update")
	}
}
