package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNotFound is returned when a lookup matches no row, so callers can
// distinguish "missing" from "the database is broken".
var ErrNotFound = errors.New("not found")

// ===================== Staff =====================

type Staff struct {
	TelegramID int64     `json:"telegram_id"`
	Name       string    `json:"name"`
	Role       string    `json:"role"`
	Active     bool      `json:"active"`
	CreatedAt  time.Time `json:"created_at"`
}

func (c *SupabaseClient) ListStaff(ctx context.Context) ([]Staff, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT telegram_id, name, role, active, created_at
		FROM staff WHERE active = true ORDER BY created_at
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Staff
	for rows.Next() {
		var s Staff
		if err := rows.Scan(&s.TelegramID, &s.Name, &s.Role, &s.Active, &s.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// EnsureStaff inserts an admin if absent so a bootstrap ID is remembered even
// after ADMIN_TELEGRAM_IDS is cleared.
// EnsureStaff inserts or reactivates a bootstrap admin from the env allowlist.
// The source column marks the row so revoking an id from ADMIN_TELEGRAM_IDS
// can actually deactivate it on the next boot.
func (c *SupabaseClient) EnsureStaff(ctx context.Context, telegramID int64, role string) error {
	_, err := c.pool.Exec(ctx, `
		INSERT INTO staff (telegram_id, name, role, source) VALUES ($1, '', $2, 'bootstrap')
		ON CONFLICT (telegram_id) DO UPDATE SET active = true, source = 'bootstrap'
	`, telegramID, role)
	return err
}

// RevokeBootstrapStaff deactivates every bootstrap-staff account that is not in
// the current allowlist. Staff granted manually through /staff add carry
// source='manual' and are never touched, so removing an admin from the env var
// genuinely revokes access instead of silently restoring it on restart.
func (c *SupabaseClient) RevokeBootstrapStaff(ctx context.Context, keep map[int64]bool) (int, error) {
	ids := make([]int64, 0, len(keep))
	for id := range keep {
		ids = append(ids, id)
	}

	var tag = pgconn.NewCommandTag("")
	var err error
	if len(ids) == 0 {
		tag, err = c.pool.Exec(ctx, `
			UPDATE staff SET active = false WHERE source = 'bootstrap' AND active = true
		`)
	} else {
		tag, err = c.pool.Exec(ctx, `
			UPDATE staff SET active = false
			 WHERE source = 'bootstrap' AND active = true
			   AND NOT (telegram_id = ANY($1))
		`, ids)
	}
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// AddStaff grants access manually; these rows are never auto-revoked.
func (c *SupabaseClient) AddStaff(ctx context.Context, telegramID int64, role string) error {
	_, err := c.pool.Exec(ctx, `
		INSERT INTO staff (telegram_id, name, role, source) VALUES ($1, '', $2, 'manual')
		ON CONFLICT (telegram_id) DO UPDATE SET role = EXCLUDED.role, active = true
	`, telegramID, role)
	return err
}

func (c *SupabaseClient) SetStaffActive(ctx context.Context, telegramID int64, active bool) error {
	tag, err := c.pool.Exec(ctx, `UPDATE staff SET active = $2 WHERE telegram_id = $1`, telegramID, active)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (c *SupabaseClient) SetStaffRole(ctx context.Context, telegramID int64, role string) error {
	switch role {
	case "admin", "operator", "viewer":
	default:
		return fmt.Errorf("unknown role %q", role)
	}
	tag, err := c.pool.Exec(ctx, `UPDATE staff SET role = $2 WHERE telegram_id = $1`, telegramID, role)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ===================== Organisation lifecycle =====================

const (
	CompanyPending   = "pending"
	CompanyActive    = "active"
	CompanySuspended = "suspended"
	CompanyDeleted   = "deleted"
)

// CreateCompany registers a new organisation. The chat is deliberately empty:
// the owner binds it later with /start <invite code>.
func (c *SupabaseClient) CreateCompany(ctx context.Context, name, notes string, byAdmin int64) (*Company, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("company name is required")
	}

	// telegram_chat_id is NOT NULL-able but must be unique; 0 is used as the
	// "not bound yet" sentinel and is rewritten when the owner registers.
	row := c.pool.QueryRow(ctx, `
		INSERT INTO companies (name, telegram_chat_id, notes, status)
		VALUES ($1, 0, $2, $3)
		RETURNING id, name, telegram_chat_id, api_key, invite_code, created_at
	`, name, notes, CompanyPending)

	var comp Company
	if err := row.Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt); err != nil {
		return nil, err
	}

	c.audit(ctx, byAdmin, "company.create", "companies", comp.ID, map[string]any{"name": name})
	return &comp, nil
}

// ListCompaniesByStatus returns organisations for admin views. An empty status
// returns everything that has not been soft-deleted.
func (c *SupabaseClient) ListCompaniesByStatus(ctx context.Context, status string) ([]Company, error) {
	query := `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
		FROM companies WHERE deleted_at IS NULL`
	args := []any{}
	if status != "" {
		query += ` AND status = $1`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC LIMIT 100`

	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Company
	for rows.Next() {
		var comp Company
		if err := rows.Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
			&comp.InviteCode, &comp.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, comp)
	}
	return out, rows.Err()
}

func (c *SupabaseClient) GetCompanyByID(ctx context.Context, id string) (*Company, error) {
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
		FROM companies WHERE id = $1 AND deleted_at IS NULL
	`, id).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// GetActiveCompanyByChatID resolves the organisation a chat owns, but only once
// it has been approved. This is what grants company-owner rights.
func (c *SupabaseClient) GetActiveCompanyByChatID(ctx context.Context, chatID int64) (*Company, error) {
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
		FROM companies
		WHERE telegram_chat_id = $1 AND status = $2 AND deleted_at IS NULL
	`, chatID, CompanyActive).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID,
		&comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// GetCompanyByInviteCodeForSignup resolves an org that still needs its owner to
// bind their chat.
func (c *SupabaseClient) GetCompanyByInviteCodeForSignup(ctx context.Context, code string) (*Company, error) {
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
		FROM companies WHERE invite_code = $1 AND deleted_at IS NULL
	`, strings.ToUpper(strings.TrimSpace(code))).Scan(&comp.ID, &comp.Name,
		&comp.TelegramChatID, &comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// BindCompanyChat links a Telegram chat to a pending organisation. It refuses to
// overwrite an existing binding so one org cannot be stolen.
func (c *SupabaseClient) BindCompanyChat(ctx context.Context, companyID string, chatID int64) error {
	tag, err := c.pool.Exec(ctx, `
		UPDATE companies SET telegram_chat_id = $2
		WHERE id = $1 AND telegram_chat_id = 0 AND deleted_at IS NULL
	`, companyID, chatID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("that organisation is no longer awaiting registration")
	}
	return nil
}

// SetCompanyStatus drives the approval lifecycle.
func (c *SupabaseClient) SetCompanyStatus(ctx context.Context, companyID, status string, byAdmin int64) error {
	switch status {
	case CompanyPending, CompanyActive, CompanySuspended:
	default:
		return fmt.Errorf("unknown status %q", status)
	}

	var query string
	switch status {
	case CompanyActive:
		query = `UPDATE companies SET status = $2, approved_at = now(), approved_by = $3
		         WHERE id = $1 AND deleted_at IS NULL`
	default:
		query = `UPDATE companies SET status = $2 WHERE id = $1 AND deleted_at IS NULL`
	}

	args := []any{companyID, status}
	if status == CompanyActive {
		args = append(args, byAdmin)
	}

	tag, err := c.pool.Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	c.audit(ctx, byAdmin, "company.status", "companies", companyID, map[string]any{"status": status})
	return nil
}

// SoftDeleteCompany hides an organisation while preserving its campaign history.
func (c *SupabaseClient) SoftDeleteCompany(ctx context.Context, companyID string, byAdmin int64) error {
	tag, err := c.pool.Exec(ctx, `
		UPDATE companies SET deleted_at = now(), status = $2
		WHERE id = $1 AND deleted_at IS NULL
	`, companyID, CompanyDeleted)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	c.audit(ctx, byAdmin, "company.delete", "companies", companyID, nil)
	return nil
}

// CountCompaniesByStatus powers the admin dashboard.
func (c *SupabaseClient) CountCompaniesByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT status, COUNT(*) FROM companies WHERE deleted_at IS NULL GROUP BY status
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		out[status] = n
	}
	return out, rows.Err()
}

// ===================== Audit =====================

// audit records an administrative action. It must never break the action it
// describes, so failures are swallowed.
func (c *SupabaseClient) audit(ctx context.Context, actor int64, action, table, id string, details map[string]any) {
	if actor == 0 {
		return
	}
	_, _ = c.pool.Exec(ctx, `
		INSERT INTO audit_log (staff_telegram_id, action, target_table, target_id, details)
		VALUES ($1, $2, $3, $4, $5)
	`, actor, action, table, id, details)
}

// GetCompanyForChat returns an organisation bound to a chat along with its
// lifecycle status, so callers can distinguish "not registered" from
// "registered but awaiting approval".
func (c *SupabaseClient) GetCompanyForChat(ctx context.Context, chatID int64) (*Company, string, error) {
	var (
		comp   Company
		status string
	)
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at, status
		FROM companies
		WHERE telegram_chat_id = $1 AND deleted_at IS NULL
	`, chatID).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt, &status)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return &comp, status, nil
}

// SelfRegisterCompany lets a company owner sign themselves up. The
// organisation is created directly in the pending state with the requesting
// owner already bound, so an admin only has to approve rather than also issue
// an invite code.
//
// The bound chat id is recorded as the applicant; staff_telegram_id in the
// audit row is nullable so the acting (non-staff) owner can be logged without
// inventing a staff identity.
func (c *SupabaseClient) SelfRegisterCompany(ctx context.Context, name, notes string, ownerChatID int64) (*Company, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("company name is required")
	}
	if len(name) > 120 {
		return nil, fmt.Errorf("company name is too long (max 120 characters)")
	}
	if ownerChatID == 0 {
		return nil, fmt.Errorf("no telegram account to bind")
	}

	// One active organisation per owner: re-registering updates the existing
	// pending application instead of creating a duplicate.
	var existing *Company
	row := c.pool.QueryRow(ctx, `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
		  FROM companies
		 WHERE telegram_chat_id = $1 AND deleted_at IS NULL
		 ORDER BY created_at DESC
		 LIMIT 1
	`, ownerChatID)
	var comp Company
	switch err := row.Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt); {
	case err == nil:
		existing = &comp
	case errors.Is(err, pgx.ErrNoRows):
		// no prior application; fall through to create one
	default:
		return nil, err
	}

	if existing != nil {
		// Already approved? Then they are simply registered.
		var status string
		if err := c.pool.QueryRow(ctx, `SELECT status FROM companies WHERE id = $1`, existing.ID).Scan(&status); err != nil {
			return nil, err
		}
		if status != CompanyPending {
			return nil, fmt.Errorf("you are already registered with %s (status: %s)", existing.Name, status)
		}
		c.audit(ctx, ownerChatID, "company.self_register_duplicate", "companies", existing.ID, map[string]any{"name": existing.Name})
		return existing, nil
	}

	// Bind the owner at insert time; status stays pending until an admin acts.
	newComp := c.pool.QueryRow(ctx, `
		INSERT INTO companies (name, telegram_chat_id, notes, status)
		VALUES ($1, $2, $3, $4)
		RETURNING id, name, telegram_chat_id, api_key, invite_code, created_at
	`, name, ownerChatID, strings.TrimSpace(notes), CompanyPending)

	var created Company
	if err := newComp.Scan(&created.ID, &created.Name, &created.TelegramChatID,
		&created.APIKey, &created.InviteCode, &created.CreatedAt); err != nil {
		return nil, err
	}

	c.audit(ctx, ownerChatID, "company.self_register", "companies", created.ID, map[string]any{"name": name})
	return &created, nil
}

// CountPendingCompanies powers the admin dashboard's pending badge.
func (c *SupabaseClient) CountPendingCompanies(ctx context.Context) (int, error) {
	var n int
	err := c.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM companies WHERE status = $1 AND deleted_at IS NULL
	`, CompanyPending).Scan(&n)
	return n, err
}
