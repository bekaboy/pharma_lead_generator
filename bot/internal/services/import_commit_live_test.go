package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

// Committing a staged import twice must not apply it twice.
//
// The status check sat outside the transaction, so two commits of the same
// batch could both read 'staged' and both write: a second copy of every
// product, and every contact applied twice on top of itself. The window is
// small but real -- a double-tapped button is enough -- and the damage is a
// duplicated catalogue that no one notices until a customer asks why the same
// medicine is listed twice.
func TestCommitImportAppliesABatchOnlyOnce(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live import-commit check")
	}
	ctx := context.Background()

	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	phone := "+2519116" + suffix
	var companyID, batchID string

	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, "zz-commit-test-"+suffix, "ZC"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create test company: %v", err)
	}
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO import_batches (company_id, kind, file_name, status, added, created_by)
		VALUES ($1, 'contacts', 'test.csv', 'staged', 1, 0) RETURNING id
	`, companyID).Scan(&batchID); err != nil {
		t.Fatalf("create test batch: %v", err)
	}

	payload, _ := json.Marshal(map[string]any{
		"phone_number": phone, "name": "Commit Test", "company_name": "Test",
		"region": "", "tags": "", "tier": "",
	})
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO import_batch_rows (batch_id, row_number, key, action, payload)
		VALUES ($1, 1, $2, 'new', $3)
	`, batchID, phone, string(payload)); err != nil {
		t.Fatalf("stage row: %v", err)
	}

	t.Cleanup(func() {
		defer c.Close()
		_, _ = c.Pool().Exec(ctx, `DELETE FROM import_batch_rows WHERE batch_id = $1`, batchID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM import_batches WHERE id = $1`, batchID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM buyers WHERE company_id = $1`, companyID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	})

	// Two commits at the same moment, as a double tap would produce.
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		applied int
		refused int
	)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.CommitImport(ctx, batchID, 0)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				applied++
			case errors.Is(err, ErrImportNotStaged):
				refused++
			}
		}()
	}
	wg.Wait()

	if applied != 1 || refused != 1 {
		t.Errorf("expected exactly one commit to apply and one to be refused, got %d applied / %d refused",
			applied, refused)
	}

	var buyers int
	if err := c.Pool().QueryRow(ctx,
		`SELECT count(*) FROM buyers WHERE company_id = $1 AND phone_number = $2`,
		companyID, phone).Scan(&buyers); err != nil {
		t.Fatalf("count buyers: %v", err)
	}
	if buyers != 1 {
		t.Errorf("the staged contact exists %d times; a double commit applied it more than once", buyers)
	}

	var status string
	if err := c.Pool().QueryRow(ctx,
		`SELECT status FROM import_batches WHERE id = $1`, batchID).Scan(&status); err != nil {
		t.Fatalf("read batch status: %v", err)
	}
	if status != "committed" {
		t.Errorf("batch status is %q after a successful commit, want committed", status)
	}
}
