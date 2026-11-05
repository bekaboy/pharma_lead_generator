package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Promotion transitions.
//
// There are two actors: an admin who asks an importer to confirm that a product
// may be advertised, and the importer who approves or declines it. Every write
// is scoped by company_id and recorded in audit_log, so a status can always be
// traced to the person who set it.

// PromotionTarget is the minimal row a request needs to notify about.
type PromotionTarget struct {
	ID   string
	Name string
}

// RequestPromotionApproval moves an importer's draft or rejected products to
// submitted and returns what changed. An empty ids slice means every eligible
// product in the organisation, which is the "all drafts" button.
func (c *SupabaseClient) RequestPromotionApproval(ctx context.Context, companyID string, ids []string, byAdmin int64) ([]PromotionTarget, error) {
	if strings.TrimSpace(companyID) == "" {
		return nil, fmt.Errorf("company id is required")
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var idFilter any
	if len(ids) > 0 {
		idFilter = ids
	}

	rows, err := tx.Query(ctx, `
		SELECT id::text, name
		  FROM medicines
		 WHERE company_id = $1
		   AND promotion_status IN ($2, $3)
		   AND ($4::text[] IS NULL OR id::text = ANY($4::text[]))
		 ORDER BY name
		 FOR UPDATE
	`, companyID, PromotionDraft, PromotionRejected, idFilter)
	if err != nil {
		return nil, err
	}
	targets := []PromotionTarget{}
	chosen := []string{}
	for rows.Next() {
		var t PromotionTarget
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			rows.Close()
			return nil, err
		}
		targets = append(targets, t)
		chosen = append(chosen, t.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(chosen) == 0 {
		return targets, nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE medicines
		   SET promotion_status = $2,
		       submitted_at = now(),
		       promotion_requested_at = now(),
		       rejection_reason = NULL
		 WHERE company_id = $1 AND id::text = ANY($3::text[])
	`, companyID, PromotionSubmitted, chosen); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	for _, t := range targets {
		c.audit(ctx, byAdmin, "promotion.request", "medicines", t.ID, map[string]any{
			"company_id": companyID,
		})
	}
	return targets, nil
}

// ApprovePromotion marks a product promotable. byChat is the importer's
// Telegram id, recorded as the reviewer.
func (c *SupabaseClient) ApprovePromotion(ctx context.Context, companyID, medicineID string, byChat int64) error {
	return c.SetProductPromotionStatus(ctx, companyID, medicineID, PromotionApproved, "", byChat)
}

// DeclinePromotion rejects a product with a reason the importer can act on.
func (c *SupabaseClient) DeclinePromotion(ctx context.Context, companyID, medicineID, reason string, byChat int64) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "declined by the importer"
	}
	return c.SetProductPromotionStatus(ctx, companyID, medicineID, PromotionRejected, reason, byChat)
}

// FlagForReview returns an approved product to the review queue. It is a no-op
// for anything that was not approved, so an admin cannot accidentally rewrite a
// draft or a rejection.
func (c *SupabaseClient) FlagForReview(ctx context.Context, companyID, medicineID string, byAdmin int64) error {
	tag, err := c.pool.Exec(ctx, `
		UPDATE medicines
		   SET promotion_status = $3,
		       promotion_requested_at = now(),
		       rejection_reason = NULL
		 WHERE id = $1 AND company_id = $2 AND promotion_status = $4
	`, medicineID, companyID, PromotionSubmitted, PromotionApproved)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	c.audit(ctx, byAdmin, "promotion.flag_for_review", "medicines", medicineID, map[string]any{
		"company_id": companyID,
	})
	return nil
}

// SubmissionCount is the number of products in one state for an organisation,
// used by the admin screens before offering a request button.
func (c *SupabaseClient) SubmissionCount(ctx context.Context, companyID, status string) (int, error) {
	var n int
	err := c.pool.QueryRow(ctx, `
		SELECT count(*) FROM medicines WHERE company_id = $1 AND promotion_status = $2
	`, companyID, status).Scan(&n)
	if errors.Is(err, context.Canceled) {
		return 0, err
	}
	return n, err
}
