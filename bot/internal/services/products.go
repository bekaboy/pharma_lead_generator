package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Product review states. A company submits products to the promotional
// organisation; an admin approves or rejects them.
const (
	PromotionDraft     = "draft"
	PromotionSubmitted = "submitted"
	PromotionApproved  = "approved"
	PromotionRejected  = "rejected"
)

// MedicineListItem is a catalogue row as shown to owners and admins.
type MedicineListItem struct {
	ID              string     `json:"id"`
	CompanyID       string     `json:"company_id"`
	CompanyName     string     `json:"company_name"`
	Name            string     `json:"name"`
	Category        string     `json:"category"`
	Unit            string     `json:"unit"`
	Price           float64    `json:"price"`
	StockQty        int        `json:"stock_qty"`
	ExpiryDate      *time.Time `json:"expiry_date,omitempty"`
	Notes           string     `json:"notes"`
	PromotionStatus string     `json:"promotion_status"`
	RejectionReason string     `json:"rejection_reason"`
	SubmittedAt     *time.Time `json:"submitted_at,omitempty"`
	ReviewedAt      *time.Time `json:"reviewed_at,omitempty"`
}

// SubmitMedicines moves a company's draft products to submitted. It returns the
// number actually submitted so the caller can report honestly when some rows
// were already submitted or rejected.
func (c *SupabaseClient) SubmitMedicines(ctx context.Context, companyID string) (int, error) {
	tag, err := c.pool.Exec(ctx, `
		UPDATE medicines
		   SET promotion_status = $2, submitted_at = now()
		 WHERE company_id = $1
		   AND promotion_status = $3
		  
	`, companyID, PromotionSubmitted, PromotionDraft)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ListSubmissions returns products awaiting review, newest first.
func (c *SupabaseClient) ListSubmissions(ctx context.Context, companyID string, limit int) ([]MedicineListItem, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT m.id, m.company_id, co.name, m.name, COALESCE(m.category,''), COALESCE(m.unit,''),
		       COALESCE(m.price,0), COALESCE(m.stock_qty,0), m.expiry_date, COALESCE(m.notes,''),
		       m.promotion_status, COALESCE(m.rejection_reason,''), m.submitted_at, m.reviewed_at
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id
		 WHERE m.promotion_status = $1 AND `
	args := []any{PromotionSubmitted}

	if companyID != "" {
		query += ` AND m.company_id = $2`
		args = append(args, companyID)
	}
	query += fmt.Sprintf(" ORDER BY m.submitted_at DESC NULLS LAST LIMIT %d", limit)

	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []MedicineListItem{}
	for rows.Next() {
		var m MedicineListItem
		if err := rows.Scan(&m.ID, &m.CompanyID, &m.CompanyName, &m.Name, &m.Category,
			&m.Unit, &m.Price, &m.StockQty, &m.ExpiryDate, &m.Notes,
			&m.PromotionStatus, &m.RejectionReason, &m.SubmittedAt, &m.ReviewedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListCompanyProducts returns one company's catalogue with review state.
func (c *SupabaseClient) ListCompanyProducts(ctx context.Context, companyID string) ([]MedicineListItem, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT m.id, m.company_id, co.name, m.name, COALESCE(m.category,''), COALESCE(m.unit,''),
		       COALESCE(m.price,0), COALESCE(m.stock_qty,0), m.expiry_date, COALESCE(m.notes,''),
		       m.promotion_status, COALESCE(m.rejection_reason,''), m.submitted_at, m.reviewed_at
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id
		 WHERE m.company_id = $1 AND 
		 ORDER BY m.name
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []MedicineListItem{}
	for rows.Next() {
		var m MedicineListItem
		if err := rows.Scan(&m.ID, &m.CompanyID, &m.CompanyName, &m.Name, &m.Category,
			&m.Unit, &m.Price, &m.StockQty, &m.ExpiryDate, &m.Notes,
			&m.PromotionStatus, &m.RejectionReason, &m.SubmittedAt, &m.ReviewedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ReviewMedicine approves or rejects a submitted product.
func (c *SupabaseClient) ReviewMedicine(ctx context.Context, medicineID string, approve bool, reason string, byAdmin int64) error {
	status := PromotionApproved
	if !approve {
		status = PromotionRejected
		reason = strings.TrimSpace(reason)
		if reason == "" {
			return fmt.Errorf("a reason is required when rejecting a product")
		}
	}

	tag, err := c.pool.Exec(ctx, `
		UPDATE medicines
		   SET promotion_status = $2, reviewed_at = now(), reviewed_by = $3,
		       rejection_reason = NULLIF($4, '')
		 WHERE id = $1 AND promotion_status = $5
	`, medicineID, status, byAdmin, reason, PromotionSubmitted)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("no submitted product with that id")
	}
	return nil
}

// ===================== Templates =====================

// ListAllTemplates returns the global message templates.
func (c *SupabaseClient) ListAllTemplates(ctx context.Context) ([]Template, error) {
	rows, err := c.pool.Query(ctx, `SELECT id, name, content, created_at FROM templates ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Template{}
	for rows.Next() {
		var t Template
		if err := rows.Scan(&t.ID, &t.Name, &t.Content, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpsertTemplate stores a template, keyed on its unique name.
func (c *SupabaseClient) UpsertTemplate(ctx context.Context, name, content string, byAdmin int64) error {
	name = strings.ToLower(strings.TrimSpace(name))
	content = strings.TrimSpace(content)
	if name == "" {
		return fmt.Errorf("template name is required")
	}
	if content == "" {
		return fmt.Errorf("template content is required")
	}
	if len(content) > 2000 {
		return fmt.Errorf("template is %d characters; keep it under 2000", len(content))
	}

	_, err := c.pool.Exec(ctx, `
		INSERT INTO templates (name, content) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET content = EXCLUDED.content
	`, name, content)
	if err == nil {
		c.audit(ctx, byAdmin, "template.upsert", "templates", name, nil)
	}
	return err
}

// DeleteTemplate removes a template.
func (c *SupabaseClient) DeleteTemplate(ctx context.Context, name string, byAdmin int64) error {
	tag, err := c.pool.Exec(ctx, `DELETE FROM templates WHERE name = $1`, strings.ToLower(strings.TrimSpace(name)))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	c.audit(ctx, byAdmin, "template.delete", "templates", name, nil)
	return nil
}

// CountSubmissions powers the admin dashboard.
func (c *SupabaseClient) CountSubmissions(ctx context.Context) (int, error) {
	var n int
	err := c.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM medicines WHERE promotion_status = $1
	`, PromotionSubmitted).Scan(&n)
	return n, errors.Join(err)
}
