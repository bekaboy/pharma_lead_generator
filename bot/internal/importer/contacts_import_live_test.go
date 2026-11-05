package importer

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

// A contact list could not be imported at all.
//
// The contacts template has always offered company_name and tier, this package
// has always parsed them, and the importer has always carried them in the
// staged payload — but the buyers table had no such columns. The staging diff
// selects them to compare an uploaded row against what is already stored, so
// every upload failed before it could even be previewed, and no contacts batch
// has ever been applied.
//
// This runs the real path against a real database — template header, parse,
// stage, apply, read back — because the fault was in the agreement between the
// schema and the queries, which nothing short of a database can check. It is
// skipped when DATABASE_URL is unset.
func TestContactsImportRoundTripsThroughLiveDatabase(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live contacts import check")
	}
	ctx := context.Background()

	c, err := services.NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	// A unique phone number so the run cannot collide with an earlier attempt
	// or with real data, and a unique invite code for the same reason.
	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	phone := "+2519119" + suffix

	var companyID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, "zz-contacts-import-test-"+suffix, "ZZ"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create test company: %v", err)
	}

	var batchID string
	// One cleanup that deletes and then closes. A separate `defer c.Close()`
	// would run before t.Cleanup does, closing the pool out from under the
	// deletes so the test left its own rows behind.
	t.Cleanup(func() {
		defer c.Close()

		// Deleting the company cascades to its contacts; the batch is tied to
		// the company too, but clear it explicitly so a failure part-way
		// through leaves nothing behind.
		if batchID != "" {
			_, _ = c.Pool().Exec(ctx, `DELETE FROM import_batch_rows WHERE batch_id = $1`, batchID)
			_, _ = c.Pool().Exec(ctx, `DELETE FROM import_batches WHERE id = $1`, batchID)
		}
		_, _ = c.Pool().Exec(ctx, `DELETE FROM buyers WHERE company_id = $1`, companyID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	})

	// Build the file from the header the template actually ships, so this
	// fails if the template and the parser ever disagree.
	header := strings.Join(services.TemplateColumnNames(services.ContactTemplateColumns), ",")
	row := strings.Join([]string{
		phone, "Selam Bekele", "Sunrise Pharmacy", "Addis Ababa", "pharmacy;wholesale", "A",
	}, ",")
	csv := header + "\n" + row + "\n"

	parsed, err := Buyers(csv)
	if err != nil {
		t.Fatalf("parse the template's own header: %v", err)
	}
	if len(parsed.Rejected) > 0 {
		t.Fatalf("the template's header produced rejected rows: %v", parsed.Rejected)
	}
	if len(parsed.Rows) != 1 {
		t.Fatalf("expected 1 parsed contact, got %d", len(parsed.Rows))
	}

	// Staging is where the missing column used to fail.
	batch, err := c.StageContactImports(ctx, companyID, "contacts.csv", parsed.Rows, 1)
	if err != nil {
		t.Fatalf("stage contacts: %v", err)
	}
	batchID = batch.ID
	if batch.Added != 1 {
		t.Errorf("expected 1 new contact staged, got added=%d updated=%d errors=%d",
			batch.Added, batch.Updated, batch.Errors)
	}

	result, err := c.CommitImport(ctx, batchID, 1)
	if err != nil {
		t.Fatalf("apply contacts: %v", err)
	}
	if result.Added != 1 {
		t.Fatalf("expected 1 contact added, got %+v", result)
	}

	// Read it back the way the contact screen does.
	buyers, err := c.ListBuyers(ctx, companyID, map[string]string{"_include_opted_out": "true"})
	if err != nil {
		t.Fatalf("list contacts: %v", err)
	}
	if len(buyers) != 1 {
		t.Fatalf("expected 1 contact after import, got %d", len(buyers))
	}

	got := buyers[0]
	if got.CompanyName != "Sunrise Pharmacy" {
		t.Errorf("company_name did not round-trip: got %q, want %q", got.CompanyName, "Sunrise Pharmacy")
	}
	if got.Tier != "A" {
		t.Errorf("tier did not round-trip: got %q, want %q", got.Tier, "A")
	}
	if got.Name != "Selam Bekele" {
		t.Errorf("name did not round-trip: got %q", got.Name)
	}
	if got.Region != "Addis Ababa" {
		t.Errorf("region did not round-trip: got %q", got.Region)
	}
}
