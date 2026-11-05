package services

import (
	"context"
	"testing"
	"time"
)

func TestPartialProductImportPreservesOmittedColumns(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-partial-import")

	var productID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO medicines (
		  company_id, name, normalised_name, generic_name, strength, category,
		  price, stock_qty, manufacturer, notes, stock_updated_at
		) VALUES ($1, 'Paracetamol 500mg', $2, 'Paracetamol', '500mg', 'Analgesics',
		          10, 300, 'GSK', 'Keep dry', now() - interval '1 day')
		RETURNING id
	`, companyID, NormalizeProductName("Paracetamol 500mg")).Scan(&productID); err != nil {
		t.Fatalf("create product: %v", err)
	}
	var stockUpdatedAt time.Time
	if err := c.Pool().QueryRow(ctx,
		`SELECT stock_updated_at FROM medicines WHERE id = $1`, productID).Scan(&stockUpdatedAt); err != nil {
		t.Fatalf("read stock timestamp: %v", err)
	}

	partial := Medicine{
		Name:        "Paracetamol 500mg",
		GenericName: "Paracetamol",
		Strength:    "500mg",
		Price:       12.5,
		Fields:      map[string]bool{"generic_name": true, "strength": true, "price": true},
	}
	batch, err := c.StageProductImports(ctx, companyID, "partial.csv", []Medicine{partial}, 0)
	if err != nil {
		t.Fatalf("stage partial: %v", err)
	}
	if batch.Updated != 1 {
		t.Fatalf("batch updated=%d, want 1", batch.Updated)
	}
	if _, err := c.CommitImport(ctx, batch.ID, 0); err != nil {
		t.Fatalf("commit partial: %v", err)
	}

	var (
		name, category, manufacturer, notes string
		price                               float64
		stock                               int
		updatedAt                           time.Time
	)
	if err := c.Pool().QueryRow(ctx, `
		SELECT name, category, manufacturer, notes, price, stock_qty, stock_updated_at
		  FROM medicines WHERE id = $1
	`, productID).Scan(&name, &category, &manufacturer, &notes, &price, &stock, &updatedAt); err != nil {
		t.Fatalf("read updated product: %v", err)
	}
	if name != "Paracetamol 500mg" || category != "Analgesics" ||
		manufacturer != "GSK" || notes != "Keep dry" || stock != 300 {
		t.Fatalf("omitted columns changed: name=%q category=%q manufacturer=%q notes=%q stock=%d",
			name, category, manufacturer, notes, stock)
	}
	if price != 12.5 {
		t.Fatalf("price = %v, want 12.5", price)
	}
	if !updatedAt.Equal(stockUpdatedAt) {
		t.Fatalf("price-only import changed stock_updated_at: %v -> %v", stockUpdatedAt, updatedAt)
	}

	newBatch, err := c.StageProductImports(ctx, companyID, "new-partial.csv", []Medicine{{
		Name: "New partial", Category: "Antibiotics",
		Fields: map[string]bool{"name": true, "category": true},
	}}, 0)
	if err != nil {
		t.Fatalf("stage new partial: %v", err)
	}
	if newBatch.Added != 1 {
		t.Fatalf("new partial batch added=%d, want 1", newBatch.Added)
	}
	if _, err := c.CommitImport(ctx, newBatch.ID, 0); err != nil {
		t.Fatalf("commit new partial: %v", err)
	}
	var (
		newPrice float64
		newStock int
		newNotes string
		newType  string
	)
	if err := c.Pool().QueryRow(ctx, `
		SELECT price, stock_qty, notes, product_type
		  FROM medicines WHERE company_id = $1 AND normalised_name = $2
	`, companyID, NormalizeProductName("New partial")).Scan(&newPrice, &newStock, &newNotes, &newType); err != nil {
		t.Fatalf("read new partial: %v", err)
	}
	if newPrice != 0 || newStock != 0 || newNotes != "" || newType != ProductTypeMedicine {
		t.Fatalf("new partial defaults = price %v stock %d notes %q type %q",
			newPrice, newStock, newNotes, newType)
	}

	renameBatch, err := c.StageProductImports(ctx, companyID, "rename.csv", []Medicine{{
		Name: "Different name", Price: 99,
		Fields: map[string]bool{"name": true, "price": true},
	}}, 0)
	if err != nil {
		t.Fatalf("stage different name: %v", err)
	}
	if renameBatch.Added != 1 || renameBatch.Updated != 0 {
		t.Fatalf("different name should be new, got added=%d updated=%d",
			renameBatch.Added, renameBatch.Updated)
	}
}
