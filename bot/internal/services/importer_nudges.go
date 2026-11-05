package services

import (
	"context"
	"strings"
	"time"
)

// StaleImporter is an importer whose catalogue has not been confirmed.
type StaleImporter struct {
	ID           string
	Name         string
	TelegramID   int64
	LastVerified *time.Time
}

// StaleImporters lists linked importers whose catalogue is older than the
// threshold. Unlinked importers are excluded: a nudge has nowhere to go until
// they accept the invite.
func (c *SupabaseClient) StaleImporters(ctx context.Context, workspaceID string, olderThan time.Duration, limit int) ([]StaleImporter, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	cutoff := time.Now().Add(-olderThan)
	rows, err := c.pool.Query(ctx, `
		SELECT id::text, name, telegram_chat_id, last_verified_at
		  FROM companies
		 WHERE deleted_at IS NULL
		   AND workspace_id = $1
		   AND COALESCE(org_type, '') = 'import'
		   AND telegram_chat_id IS NOT NULL
		   AND (last_verified_at IS NULL OR last_verified_at < $2)
		 ORDER BY last_verified_at NULLS FIRST, name
		 LIMIT $3
	`, workspaceID, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []StaleImporter{}
	for rows.Next() {
		var s StaleImporter
		if err := rows.Scan(&s.ID, &s.Name, &s.TelegramID, &s.LastVerified); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MarkImporterVerified records that the importer confirmed its catalogue is
// current. The audit row names the importer's own chat, so the timeline shows
// the confirmation came from them rather than from an operator.
func (c *SupabaseClient) MarkImporterVerified(ctx context.Context, companyID string, actor int64) error {
	tag, err := c.pool.Exec(ctx, `
		UPDATE companies SET last_verified_at = now() WHERE id = $1 AND deleted_at IS NULL
	`, companyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	c.audit(ctx, actor, "importer_verified", "companies", companyID, nil)
	return nil
}

// LastNudgeAt returns when this importer was last asked to confirm. The audit
// log is used instead of a new column so the history stays in one place.
func (c *SupabaseClient) LastNudgeAt(ctx context.Context, workspaceID, companyID string) (*time.Time, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, nil
	}
	var at *time.Time
	if err := c.pool.QueryRow(ctx, `
		SELECT max(created_at) FROM audit_log
		 WHERE action = 'importer_nudge' AND target_id = $1 AND workspace_id = $2
	`, companyID, workspaceID).Scan(&at); err != nil {
		return nil, err
	}
	return at, nil
}

// RecordImporterNudge logs that a nudge was sent, so the ticker respects the
// interval across restarts.
func (c *SupabaseClient) RecordImporterNudge(ctx context.Context, workspaceID, companyID string, actor int64) {
	// The audit helper drops actor 0, and the scheduler has no Telegram actor.
	// The nudge record is what prevents a restart from re-sending every six
	// hours, so it must always be written.
	var staff any
	if actor != 0 {
		staff = actor
	}
	_, _ = c.pool.Exec(ctx, `
		INSERT INTO audit_log (staff_telegram_id, action, target_table, target_id, workspace_id)
		VALUES ($1, 'importer_nudge', 'companies', $2, $3)
	`, staff, companyID, workspaceID)
}

// ImporterSummary is one row of the /importer list.
type ImporterSummary struct {
	ID           string
	Name         string
	TelegramID   int64
	LastVerified *time.Time
	ProductCount int
}

// ListImporters lists importer organisations with their link and catalogue
// state, so an operator can see who is bound and who is stale at a glance.
func (c *SupabaseClient) ListImporters(ctx context.Context, workspaceID string, limit int) ([]ImporterSummary, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrWorkspaceRequired
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := c.pool.Query(ctx, `
		SELECT c.id::text, c.name, COALESCE(c.telegram_chat_id, 0), c.last_verified_at,
		       (SELECT count(*) FROM medicines m WHERE m.company_id = c.id)
		  FROM companies c
		 WHERE c.deleted_at IS NULL
		   AND c.workspace_id = $1
		   AND COALESCE(c.org_type, '') = 'import'
		 ORDER BY c.name
		 LIMIT $2
	`, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ImporterSummary{}
	for rows.Next() {
		var s ImporterSummary
		if err := rows.Scan(&s.ID, &s.Name, &s.TelegramID, &s.LastVerified, &s.ProductCount); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
