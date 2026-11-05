package services

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDigestCountsAndOncePerDay(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	ws := liveWorkspaceID(t, c)
	senderID := createLiveCompany(t, c, "zz-digest-sender")
	importerName := "zz-digest-importer"
	importerID := createLiveCompany(t, c, importerName)
	if _, err := c.Pool().Exec(ctx,
		`UPDATE companies SET org_type = 'import', last_verified_at = NULL WHERE id = $1`,
		importerID); err != nil {
		t.Fatalf("mark importer: %v", err)
	}
	if _, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:       importerID,
		Name:            "Zz Digest Pending",
		Price:           1,
		StockQty:        1,
		ProductType:     ProductTypeMedicine,
		PromotionStatus: PromotionSubmitted,
	}, 1); err != nil {
		t.Fatalf("pending product: %v", err)
	}

	phone := "+251950000001"
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO buyers (company_id, phone_number, name, opt_in)
		VALUES ($1, $2, 'Unlinked Digest', true)
	`, senderID, phone); err != nil {
		t.Fatalf("buyer: %v", err)
	}
	for _, eventType := range []string{EventQuoteRequested, EventConsentWithdrawn} {
		if _, err := c.RecordCustomerEvent(ctx, CustomerEvent{
			CompanyID: senderID, Phone: phone, EventType: eventType,
		}); err != nil {
			t.Fatalf("event %s: %v", eventType, err)
		}
	}

	since := time.Now().Add(-time.Hour)
	d, err := c.BuildDigest(ctx, ws, since)
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	if d.StaleImporterCount < 1 || d.PendingApprovals < 1 || d.UnlinkedWholesalers < 1 ||
		d.NewLeads < 1 || d.OptOuts < 1 {
		t.Fatalf("digest is missing fixtures: %+v", d)
	}
	found := false
	for _, name := range d.StaleImporters {
		if strings.HasPrefix(name, importerName) {
			found = true
		}
	}
	if !found {
		t.Fatalf("stale importers = %v", d.StaleImporters)
	}

	if err := c.RecordDigest(ctx, ws, d); err != nil {
		t.Fatalf("record digest: %v", err)
	}
	due, err := c.DigestDue(ctx, ws, time.Now())
	if err != nil {
		t.Fatalf("digest due: %v", err)
	}
	if due {
		t.Fatal("a digest recorded today must not be due again")
	}
}
