package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// A hard delete removes the organisation, its products and the media rows, and
// reports the object keys so the caller can clean R2.
func TestHardDeleteCompanyCleansUpDeleteableOrganisation(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live hard-delete check")
	}
	ctx := context.Background()

	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer c.Close()

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	var companyID, productID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, "zz-delete-test-"+suffix, "ZT"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create company: %v", err)
	}
	defer func() {
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	}()

	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO medicines (company_id, name) VALUES ($1, $2) RETURNING id
	`, companyID, "Test product "+suffix).Scan(&productID); err != nil {
		t.Fatalf("create product: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO media (company_id, owner_type, owner_id, kind, file_name, object_key, mime_type, uploaded_by)
		VALUES ($1, 'company', $1, 'license', 'licence.pdf', $2, 'application/pdf', 0)
	`, companyID, "licences/"+suffix+".pdf"); err != nil {
		t.Fatalf("create media: %v", err)
	}

	keys, err := c.CompanyMediaKeys(ctx, companyID)
	if err != nil {
		t.Fatalf("media keys: %v", err)
	}
	if len(keys) != 1 || keys[0] != "licences/"+suffix+".pdf" {
		t.Fatalf("media keys = %v", keys)
	}

	if err := c.HardDeleteCompany(ctx, companyID, 0); err != nil {
		t.Fatalf("hard delete: %v", err)
	}

	for name, query := range map[string]string{
		"company": `SELECT count(*) FROM companies WHERE id = $1`,
		"product": `SELECT count(*) FROM medicines WHERE id = $1`,
		"media":   `SELECT count(*) FROM media WHERE company_id = $1`,
	} {
		arg := companyID
		if name == "product" {
			arg = productID
		}
		var n int
		if err := c.Pool().QueryRow(ctx, query, arg).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", name, err)
		}
		if n != 0 {
			t.Errorf("%s rows left behind: %d", name, n)
		}
	}
}

// The Continue setup and missing-licence views are backed by two filters on
// the shared company query. A licence is a media row, not a number, so the
// filter must be an EXISTS over media rather than a column comparison.
func TestCompanyFiltersForSetupAndLicence(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live filter check")
	}
	ctx := context.Background()

	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer c.Close()

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	prefix := "zz-filter-" + suffix
	ids := map[string]string{}
	for i, name := range []string{prefix + " incomplete", prefix + " complete", prefix + " suspended"} {
		var id string
		if err := c.Pool().QueryRow(ctx, `
			INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
		`, name, fmt.Sprintf("ZF%s%d", suffix, i)).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		ids[name] = id
	}
	defer func() {
		for _, id := range ids {
			_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, id)
		}
	}()

	if _, err := c.Pool().Exec(ctx, `UPDATE companies SET profile_complete = true WHERE id = $1`, ids[prefix+" complete"]); err != nil {
		t.Fatalf("complete profile: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `UPDATE companies SET profile_complete = true, status = 'suspended' WHERE id = $1`, ids[prefix+" suspended"]); err != nil {
		t.Fatalf("suspend company: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO media (company_id, owner_type, owner_id, kind, file_name, object_key, mime_type, uploaded_by)
		VALUES ($1, 'company', $1, 'license', 'licence.pdf', $2, 'application/pdf', 0)
	`, ids[prefix+" complete"], "licences/"+suffix+"-filter.pdf"); err != nil {
		t.Fatalf("create licence: %v", err)
	}

	incomplete, err := c.FindCompanies(ctx, CompanyQuery{Search: prefix, ProfileIncomplete: true, Limit: 10})
	if err != nil {
		t.Fatalf("incomplete filter: %v", err)
	}
	if incomplete.Total != 1 || len(incomplete.Items) != 1 || incomplete.Items[0].ID != ids[prefix+" incomplete"] {
		t.Fatalf("incomplete filter = %+v, want only the unfinished organisation", incomplete.Items)
	}

	missing, err := c.FindCompanies(ctx, CompanyQuery{Search: prefix, MissingLicense: true, IncludeSuspended: true, Limit: 10})
	if err != nil {
		t.Fatalf("missing licence filter: %v", err)
	}
	if missing.Total != 2 {
		t.Fatalf("missing licence total = %d, want 2", missing.Total)
	}
	for _, item := range missing.Items {
		if item.ID == ids[prefix+" complete"] {
			t.Fatalf("organisation with a licence was listed as missing: %+v", item)
		}
	}

	withLicence, err := c.FindCompanies(ctx, CompanyQuery{Search: prefix, HasLicense: true, IncludeSuspended: true, Limit: 10})
	if err != nil {
		t.Fatalf("has-licence filter: %v", err)
	}
	if withLicence.Total != 1 || len(withLicence.Items) != 1 || withLicence.Items[0].ID != ids[prefix+" complete"] {
		t.Fatalf("has-licence filter = %+v, want only the licensed organisation", withLicence.Items)
	}
}

// CreateProduct must persist the equipment, packaging and bulk columns, and
// UpdateProduct must be able to change them. These were new columns; a typo in
// one SELECT or INSERT would otherwise only show up on the screen.
func TestEquipmentProductRoundTrips(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live product check")
	}
	ctx := context.Background()

	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer c.Close()

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	var companyID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, "zz-equipment-test-"+suffix, "ZE"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create company: %v", err)
	}
	defer func() {
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	}()

	created, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:      companyID,
		ProductType:    ProductTypeEquipment,
		EquipmentName:  "Digital thermometer " + suffix,
		Brand:          "AccuMed",
		EquipmentInfo:  "Non-contact infrared",
		OriginCountry:  "China",
		Price:          850,
		BulkPrice:      780,
		BulkMinQty:     10,
		UnitsPerBox:    1,
		BoxesPerCarton: 20,
	}, 0)
	if err != nil {
		t.Fatalf("create product: %v", err)
	}
	if created.ProductType != ProductTypeEquipment {
		t.Errorf("product_type = %q", created.ProductType)
	}
	if created.BulkMinQty != 10 || created.UnitsPerBox != 1 || created.BoxesPerCarton != 20 {
		t.Errorf("packaging did not round-trip: %+v", created)
	}

	loaded, err := c.ProductByShortID(ctx, liveWorkspaceID(t, c), ShortID(created.ID))
	if err != nil {
		t.Fatalf("load product: %v", err)
	}
	if loaded.EquipmentName == "" || loaded.EquipmentInfo != "Non-contact infrared" {
		t.Errorf("equipment fields did not round-trip: %+v", loaded)
	}
	if loaded.OriginCountry != "China" || loaded.BulkPrice != 780 {
		t.Errorf("origin or bulk price did not round-trip: %+v", loaded)
	}

	byEquipment, err := c.FindProducts(ctx, ProductQuery{Search: "Digital thermometer " + suffix, Limit: 10})
	if err != nil {
		t.Fatalf("search by equipment name: %v", err)
	}
	if byEquipment.Total != 1 || len(byEquipment.Items) != 1 || byEquipment.Items[0].ID != created.ID {
		t.Errorf("equipment search = %+v, want only the created product", byEquipment.Items)
	}

	if _, err := c.UpdateProduct(ctx, companyID, created.ID, 0, map[string]string{
		"units_per_box":    "10",
		"boxes_per_carton": "5",
		"product_type":     ProductTypeMedicine,
	}); err != nil {
		t.Fatalf("update product: %v", err)
	}

	updated, err := c.ProductByShortID(ctx, liveWorkspaceID(t, c), ShortID(created.ID))
	if err != nil {
		t.Fatalf("reload product: %v", err)
	}
	if updated.UnitsPerBox != 10 || updated.BoxesPerCarton != 5 {
		t.Errorf("packaging update did not persist: %+v", updated)
	}
	if updated.ProductType != ProductTypeMedicine {
		t.Errorf("product_type update did not persist: %q", updated.ProductType)
	}

	general, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:   companyID,
		ProductType: ProductTypeGeneral,
		Brand:       "General item " + suffix,
	}, 0)
	if err != nil {
		t.Fatalf("create general product: %v", err)
	}
	if general.ProductType != ProductTypeGeneral {
		t.Errorf("general product_type = %q, want %q", general.ProductType, ProductTypeGeneral)
	}
}
