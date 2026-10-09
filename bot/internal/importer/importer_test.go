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

func TestMedicinesRequiresExactHeader(t *testing.T) {
	// Contact headers must not be accepted as medicines: that mix-up is the bug
	// that wrote catalogue rows into the buyers table.
	_, err := Medicines("phone_number,name,region,tags,opt_in\n0919812445,Bob,Addis,,true\n")
	if err == nil {
		t.Fatal("a contact CSV must not parse as medicines")
	}
	if !strings.Contains(err.Error(), "header") {
		t.Errorf("error %q should explain the header problem", err)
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
