package services

import (
	"bytes"
	"encoding/csv"
	"testing"
	"time"
)

func TestOrgReportCSV(t *testing.T) {
	expires := time.Date(2027, time.March, 31, 0, 0, 0, 0, time.UTC)
	r := &OrgReport{
		CompanyName:       "Acme, Inc.",
		OrgType:           OrgTypeDistributor,
		Status:            "active",
		Location:          "Addis Ababa",
		Phone:             "+251900000000",
		TINNumber:         "123456",
		LicenseNumber:     "LIC-1",
		LicenseType:       "wholesale",
		LicenseExpiresAt:  &expires,
		ProfileComplete:   true,
		CreatedAt:         time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC),
		ContactsTotal:     10,
		ContactsOptedIn:   8,
		TelegramReachable: 6,
		TelegramOptedIn:   4,
		ConsentWithdrawn:  2,
		Leads:             3,
		Replies:           2,
		ChannelPosts:      4,
		LicenceDocuments:  1,
		ProductsTotal:     7,
		Medicines:         5,
		Equipment:         1,
		General:           1,
		Draft:             2,
		Submitted:         1,
		Approved:          3,
		Rejected:          1,
		WithPrice:         5,
		WithoutPrice:      2,
		InStock:           4,
		OutOfStock:        3,
		WithImage:         6,
		MissingImage:      1,
		Expired:           1,
		Expiring30:        2,
		Expiring90:        1,
		TopCategories:     []CategoryCount{{Name: "Analgesics", Count: 4}, {Name: "Antibiotics", Count: 2}},
	}
	data, err := OrgReportCSV(r)
	if err != nil {
		t.Fatalf("OrgReportCSV: %v", err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("CSV has %d rows, want 2", len(rows))
	}
	values := map[string]string{}
	for i, header := range rows[0] {
		values[header] = rows[1][i]
	}
	checks := map[string]string{
		"organisation":       "Acme, Inc.",
		"org_type":           "Distributor",
		"profile_complete":   "yes",
		"license_expires_at": "2027-03-31",
		"created_at":         "2026-01-02",
		"contacts_total":     "10",
		"consent_withdrawn":  "2",
		"with_price":         "5",
		"missing_image":      "1",
		"top_categories":     "Analgesics (4); Antibiotics (2)",
	}
	for header, want := range checks {
		if got := values[header]; got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestOrgReportProductsCSV(t *testing.T) {
	expires := time.Date(2027, time.March, 31, 0, 0, 0, 0, time.UTC)
	products := []ReportProduct{{
		Name:            "Panadol 500mg",
		ProductType:     ProductTypeMedicine,
		Category:        "Analgesics",
		Unit:            "tablet",
		Brand:           "Panadol",
		GenericName:     "Paracetamol",
		Strength:        "500mg",
		DosageForm:      "tablet",
		Manufacturer:    "GSK",
		PackSize:        "10x10",
		RXRequired:      true,
		Price:           12.5,
		BulkPrice:       10,
		BulkMinQty:      100,
		StockQty:        40,
		UnitsPerBox:     100,
		BoxesPerCarton:  10,
		ExpiryDate:      &expires,
		OriginCountry:   "UK",
		HasImage:        true,
		PromotionStatus: "approved",
		Notes:           "Keep cool",
	}}
	data, err := OrgReportProductsCSV(products)
	if err != nil {
		t.Fatalf("OrgReportProductsCSV: %v", err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("CSV has %d rows, want 2", len(rows))
	}
	values := map[string]string{}
	for i, header := range rows[0] {
		values[header] = rows[1][i]
	}
	checks := map[string]string{
		"name":         "Panadol 500mg",
		"product_type": "Medicine",
		"rx_required":  "true",
		"price":        "12.50",
		"bulk_price":   "10.00",
		"expiry_date":  "2027-03-31",
		"has_image":    "yes",
		"status":       "approved",
	}
	for header, want := range checks {
		if got := values[header]; got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if len(rows[0]) != 24 {
		t.Errorf("product CSV has %d columns, want 24", len(rows[0]))
	}
}
