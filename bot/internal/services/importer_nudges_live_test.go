package services

import (
	"context"
	"testing"
	"time"
)

func TestImporterNudgeEligibilityAndVerification(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	ws := liveWorkspaceID(t, c)
	staleID := createLiveCompany(t, c, "zz-nudge-stale")
	freshID := createLiveCompany(t, c, "zz-nudge-fresh")
	if _, err := c.Pool().Exec(ctx, `
		UPDATE companies
		   SET org_type = 'import', telegram_chat_id = 910000001,
		       last_verified_at = $2
		 WHERE id = $1
	`, staleID, time.Now().Add(-40*24*time.Hour)); err != nil {
		t.Fatalf("mark stale: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `
		UPDATE companies
		   SET org_type = 'import', telegram_chat_id = 910000002,
		       last_verified_at = now()
		 WHERE id = $1
	`, freshID); err != nil {
		t.Fatalf("mark fresh: %v", err)
	}

	importers, err := c.ListImporters(ctx, ws, 200)
	if err != nil {
		t.Fatalf("list importers: %v", err)
	}
	listed := false
	for _, imp := range importers {
		if imp.ID == staleID && imp.TelegramID == 910000001 {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("/importer list is missing the fixture: %+v", importers)
	}

	stale, err := c.StaleImporters(ctx, ws, 30*24*time.Hour, 100)
	if err != nil {
		t.Fatalf("stale importers: %v", err)
	}
	got := map[string]bool{}
	for _, s := range stale {
		got[s.ID] = true
	}
	if !got[staleID] {
		t.Fatalf("a 40-day-old catalogue must be stale: %v", got)
	}
	if got[freshID] {
		t.Fatalf("a confirmed catalogue must not be stale: %v", got)
	}

	if err := c.MarkImporterVerified(ctx, staleID, 910000001); err != nil {
		t.Fatalf("verify: %v", err)
	}
	var verified *time.Time
	if err := c.Pool().QueryRow(ctx,
		`SELECT last_verified_at FROM companies WHERE id = $1`, staleID).Scan(&verified); err != nil {
		t.Fatalf("read verified: %v", err)
	}
	if verified == nil || time.Since(*verified) > time.Minute {
		t.Fatalf("last_verified_at = %v", verified)
	}
	var audit int
	if err := c.Pool().QueryRow(ctx, `
		SELECT count(*) FROM audit_log
		 WHERE action = 'importer_verified' AND target_id = $1
	`, staleID).Scan(&audit); err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if audit != 1 {
		t.Fatalf("verified audit rows = %d", audit)
	}

	if last, err := c.LastNudgeAt(ctx, ws, staleID); err != nil || last != nil {
		t.Fatalf("unexpected previous nudge: %v, %v", last, err)
	}
	c.RecordImporterNudge(ctx, ws, staleID, 0)
	last, err := c.LastNudgeAt(ctx, ws, staleID)
	if err != nil || last == nil {
		t.Fatalf("scheduler nudge was not recorded: %v, %v", last, err)
	}
}
