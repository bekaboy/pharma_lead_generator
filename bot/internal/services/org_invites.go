package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Organisation invites bind an importer's Telegram account to their company.
//
// The token is carried in a t.me deep link, so it is treated as a bearer
// credential: only its SHA-256 hash is stored, it expires, and it is single
// use. A leaked database therefore cannot be replayed into a binding.

const OrgInviteTTL = 7 * 24 * time.Hour

var (
	// ErrInviteInvalid covers unknown, expired and already-used tokens. The
	// caller must not distinguish them: doing so tells a guesser whether a
	// token existed at all.
	ErrInviteInvalid = errors.New("invite is invalid or expired")
	// ErrCompanyBound means the organisation is already linked to a different
	// Telegram account. This is refused rather than silently rebound.
	ErrCompanyBound = errors.New("organisation is already linked to another Telegram account")
)

// NewOrgInvite creates a single-use invite and returns the raw token. The token
// is never stored, so it must be shown to the operator now.
func (c *SupabaseClient) NewOrgInvite(ctx context.Context, companyID string, createdBy int64) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(OrgInviteTTL)

	tag, err := c.pool.Exec(ctx, `
		INSERT INTO org_invites (company_id, token_hash, role, expires_at, created_by)
		SELECT $1, $2, 'importer', $3, $4
		 WHERE EXISTS (
		       SELECT 1 FROM companies
		        WHERE id = $1 AND org_type = 'import'
		          AND telegram_chat_id IS NULL AND deleted_at IS NULL)
	`, companyID, hashInvite(token), expires, createdBy)
	if err != nil {
		return "", time.Time{}, err
	}
	if tag.RowsAffected() == 0 {
		return "", time.Time{}, fmt.Errorf("organisation is not an unlinked importer")
	}
	c.audit(ctx, createdBy, "create_org_invite", "companies", companyID, nil)
	return token, expires, nil
}

// ConsumeOrgInvite binds the token's company to chatID. A company already bound
// to the same chat is accepted idempotently; a different chat is refused.
func (c *SupabaseClient) ConsumeOrgInvite(ctx context.Context, token string, chatID int64) (*Company, error) {
	if token == "" || chatID == 0 {
		return nil, ErrInviteInvalid
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var (
		companyID string
		boundTo   int64
	)
	err = tx.QueryRow(ctx, `
		SELECT i.company_id, COALESCE(co.telegram_chat_id, 0)
		  FROM org_invites i
		  JOIN companies co ON co.id = i.company_id AND co.deleted_at IS NULL
		 WHERE i.token_hash = $1
		   AND i.used_at IS NULL
		   AND i.expires_at > now()
		 FOR UPDATE OF i
	`, hashInvite(token)).Scan(&companyID, &boundTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInviteInvalid
	}
	if err != nil {
		return nil, err
	}
	if boundTo != 0 && boundTo != chatID {
		return nil, ErrCompanyBound
	}

	if _, err := tx.Exec(ctx, `
		UPDATE companies SET telegram_chat_id = $2 WHERE id = $1
	`, companyID, chatID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE org_invites SET used_at = now() WHERE token_hash = $1
	`, hashInvite(token)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	c.audit(ctx, chatID, "consume_org_invite", "companies", companyID, nil)
	// Get the workspace from the company to make the lookup tenant-safe.
	var ws string
	if err := c.pool.QueryRow(ctx, `SELECT workspace_id FROM companies WHERE id = $1`, companyID).Scan(&ws); err != nil {
		return nil, err
	}
	return c.GetCompanyByID(ctx, ws, companyID)
}

// OrgInviteLink builds the t.me deep link for a token. It is empty when the bot
// username is unknown, refusing to guess a URL that would send importers to the
// wrong bot.
func OrgInviteLink(username, token string) string {
	username = normalizeBotUsername(username)
	if username == "" || token == "" {
		return ""
	}
	return "https://t.me/" + username + "?start=i_" + token
}

func normalizeBotUsername(username string) string {
	return strings.TrimPrefix(strings.TrimSpace(username), "@")
}

func hashInvite(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// FindImporterForChat resolves the importer organisation bound to a Telegram
// chat. A company that is not an importer returns nil, so the caller can fall
// through to the wholesaler and owner paths.
//
// The workspace is read from the company row rather than supplied by the
// caller: importers and owners are not staff, so their Telegram id does not
// resolve to a workspace on its own, and the chat binding is the identity they
// actually hold. Only the person who controls the chat can be bound to it, so
// this cannot be used to read another tenant's organisation.
func (c *SupabaseClient) FindImporterForChat(ctx context.Context, chatID int64) (*CompanyProfile, error) {
	if chatID == 0 {
		return nil, nil
	}
	var (
		id string
		ws string
	)
	err := c.pool.QueryRow(ctx, `
		SELECT id::text, workspace_id
		  FROM companies
		 WHERE telegram_chat_id = $1 AND deleted_at IS NULL
		 LIMIT 1
	`, chatID).Scan(&id, &ws)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	profile, err := c.LoadCompanyProfile(ctx, ws, id)
	if err != nil {
		return nil, err
	}
	if profile.OrgType != OrgTypeImport {
		return nil, nil
	}
	return profile, nil
}

// SetPromotionsPaused hides or restores an importer's catalogue without
// touching any product's review state, so pausing is reversible and never
// looks like a rejection.
func (c *SupabaseClient) SetPromotionsPaused(ctx context.Context, companyID string, paused bool) error {
	tag, err := c.pool.Exec(ctx,
		`UPDATE companies SET promotions_paused = $2 WHERE id = $1 AND deleted_at IS NULL`,
		companyID, paused)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetProductPromotionStatus is the importer's own decision on a product. It is
// scoped by company_id, so a short id from a callback cannot reach another
// importer's row.
func (c *SupabaseClient) SetProductPromotionStatus(ctx context.Context, companyID, medicineID, status, reason string, byChat int64) error {
	switch status {
	case PromotionDraft, PromotionSubmitted, PromotionApproved, PromotionRejected:
	default:
		return fmt.Errorf("unknown promotion status %q", status)
	}
	if status == PromotionRejected && strings.TrimSpace(reason) == "" {
		reason = "declined by the importer"
	}

	tag, err := c.pool.Exec(ctx, `
		UPDATE medicines
		   SET promotion_status = $3,
		       reviewed_at = now(),
		       reviewed_by = NULLIF($4, 0),
		       rejection_reason = NULLIF($5, '')
		 WHERE id = $1 AND company_id = $2
	`, medicineID, companyID, status, byChat, strings.TrimSpace(reason))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	c.audit(ctx, byChat, "promotion."+status, "medicines", medicineID, map[string]any{
		"company_id": companyID,
		"reason":     strings.TrimSpace(reason),
	})
	return nil
}
