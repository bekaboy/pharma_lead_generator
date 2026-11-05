package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Workspace is one admin's isolated slice of the database.
//
// Everything the bot builds (organisations, products, buyers, media, imports,
// audit rows) belongs to exactly one workspace. The mini app is isolated by a
// different key: HTTPSMSUserID is the httpSMS account whose phones and messages
// the workspace may see. The two are linked here so a Telegram id resolves to
// both in one lookup.
type Workspace struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	OwnerTelegramID int64     `json:"owner_telegram_id"`
	HTTPSMSUserID   string    `json:"httpsms_user_id"`
	SenderNumber    string    `json:"sender_number"`
	CreatedAt       time.Time `json:"created_at"`
}

// ErrNoWorkspace means the Telegram user is not attached to any workspace.
var ErrNoWorkspace = errors.New("telegram user has no workspace")

// ErrWorkspaceRequired is returned by queries that must be tenant-scoped when
// the caller supplies no workspace. Failing closed is deliberate: an empty
// workspace would otherwise widen the query to every tenant.
var ErrWorkspaceRequired = errors.New("workspace id is required")

const workspaceColumns = `id, name, owner_telegram_id, httpsms_user_id, sender_number, created_at`

func scanWorkspace(row pgx.Row) (*Workspace, error) {
	var w Workspace
	if err := row.Scan(&w.ID, &w.Name, &w.OwnerTelegramID, &w.HTTPSMSUserID,
		&w.SenderNumber, &w.CreatedAt); err != nil {
		if errors.Is(err, errNoRowsSentinel) {
			return nil, ErrNoWorkspace
		}
		return nil, err
	}
	return &w, nil
}

// GetWorkspaceByTelegramID resolves the workspace an active staff member belongs
// to. Inactive staff resolve to ErrNoWorkspace, which is what makes revocation
// immediate: the next command fails closed without a redeploy.
func (c *SupabaseClient) GetWorkspaceByTelegramID(ctx context.Context, telegramID int64) (*Workspace, error) {
	return scanWorkspace(c.pool.QueryRow(ctx, `
		SELECT w.id, w.name, w.owner_telegram_id, w.httpsms_user_id,
		       w.sender_number, w.created_at
		  FROM workspaces w
		  JOIN staff s ON s.workspace_id = w.id
		 WHERE s.telegram_id = $1 AND s.active = true
	`, telegramID))
}

// GetWorkspaceByID resolves a workspace by its primary key.
func (c *SupabaseClient) GetWorkspaceByID(ctx context.Context, id string) (*Workspace, error) {
	return scanWorkspace(c.pool.QueryRow(ctx, `
		SELECT `+workspaceColumns+` FROM workspaces WHERE id = $1
	`, id))
}

// GetWorkspaceByHTTPSMSUserID maps an API user (from an inbound webhook, for
// example) back to its workspace.
func (c *SupabaseClient) GetWorkspaceByHTTPSMSUserID(ctx context.Context, userID string) (*Workspace, error) {
	return scanWorkspace(c.pool.QueryRow(ctx, `
		SELECT `+workspaceColumns+` FROM workspaces WHERE httpsms_user_id = $1
	`, userID))
}

// ListWorkspaces returns every workspace, oldest first.
func (c *SupabaseClient) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT `+workspaceColumns+` FROM workspaces ORDER BY created_at
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Workspace
	for rows.Next() {
		var w Workspace
		if err := rows.Scan(&w.ID, &w.Name, &w.OwnerTelegramID, &w.HTTPSMSUserID,
			&w.SenderNumber, &w.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// WorkspaceForCompanyID resolves the workspace that owns an organisation. It is
// used where the caller has a company id but no staff session, such as a buyer
// asking for offers.
func (c *SupabaseClient) WorkspaceForCompanyID(ctx context.Context, companyID string) (string, error) {
	if strings.TrimSpace(companyID) == "" {
		return "", ErrWorkspaceRequired
	}
	var id string
	err := c.pool.QueryRow(ctx, `
		SELECT workspace_id FROM companies WHERE id = $1 AND deleted_at IS NULL
	`, companyID).Scan(&id)
	if errors.Is(err, errNoRowsSentinel) {
		return "", ErrNotFound
	}
	return id, err
}

// DefaultWorkspaceID is the oldest workspace. It is used only by flows that run
// without an authenticated admin (a company owner self-registering from
// /start), which predate workspaces and continue to land in Admin A's tenant.
func (c *SupabaseClient) DefaultWorkspaceID(ctx context.Context) (string, error) {
	var id string
	err := c.pool.QueryRow(ctx, `
		SELECT id FROM workspaces ORDER BY created_at LIMIT 1
	`).Scan(&id)
	if errors.Is(err, errNoRowsSentinel) {
		return "", ErrNoWorkspace
	}
	return id, err
}

// WorkspaceSender returns the credentials an outbound SMS from this workspace
// must use. The key is read from the httpSMS users table rather than duplicated
// in workspaces, so there is exactly one place it can drift.
func (c *SupabaseClient) WorkspaceSender(ctx context.Context, workspaceID string) (userID, apiKey, from string, err error) {
	err = c.pool.QueryRow(ctx, `
		SELECT w.httpsms_user_id, COALESCE(u.api_key, ''), w.sender_number
		  FROM workspaces w
		  LEFT JOIN users u ON u.id = w.httpsms_user_id
		 WHERE w.id = $1
	`, workspaceID).Scan(&userID, &apiKey, &from)
	if errors.Is(err, errNoRowsSentinel) {
		return "", "", "", ErrNoWorkspace
	}
	if err != nil {
		return "", "", "", err
	}
	if strings.TrimSpace(apiKey) == "" {
		return userID, "", from, fmt.Errorf("workspace %s has no httpSMS api key", workspaceID)
	}
	return userID, apiKey, from, nil
}

// PhoneRegistered reports whether the workspace's sender number is paired with
// an Android handset under its own httpSMS account.
//
// This is the guard that turns the current silent failure (a message stored for
// a sender that no phone polls, so it is never delivered) into a visible error
// the operator can act on.
func (c *SupabaseClient) PhoneRegistered(ctx context.Context, userID, phoneNumber string) (bool, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(phoneNumber) == "" {
		return false, nil
	}
	var n int
	err := c.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM phones WHERE user_id = $1 AND phone_number = $2
	`, userID, phoneNumber).Scan(&n)
	return n > 0, err
}

// EnsureWorkspaceUsers makes sure every workspace has an httpSMS user row, so
// the mini app login has an account to mint a token for and outbound SMS has a
// key to authenticate with.
//
// A key is generated once and never overwritten: rotating an existing key would
// silently break a paired Android phone until it is reconfigured. Admin A's
// system-user-api-key therefore survives untouched.
func (c *SupabaseClient) EnsureWorkspaceUsers(ctx context.Context) error {
	spaces, err := c.ListWorkspaces(ctx)
	if err != nil {
		return err
	}
	for _, w := range spaces {
		if strings.TrimSpace(w.HTTPSMSUserID) == "" {
			return fmt.Errorf("workspace %s has no httpsms_user_id", w.Name)
		}

		var exists bool
		if err := c.pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, w.HTTPSMSUserID,
		).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}

		key, err := generateAPIKey()
		if err != nil {
			return err
		}
		if _, err := c.pool.Exec(ctx, `
			INSERT INTO users (id, email, api_key, timezone, created_at, updated_at)
			VALUES ($1, $2, $3, 'UTC', $4, $4)
			ON CONFLICT (id) DO NOTHING
		`, w.HTTPSMSUserID, w.HTTPSMSUserID+"@httpsms.local", key, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

// generateAPIKey mirrors the shape the API itself generates ("uk_" + 64 hex),
// so a key created here is indistinguishable from one created at login.
func generateAPIKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "uk_" + hex.EncodeToString(buf), nil
}

// WorkspaceAdmins returns the Telegram ids that should receive this workspace's
// operator messages (digest, nudges).
func (c *SupabaseClient) WorkspaceAdmins(ctx context.Context, workspaceID string) ([]int64, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT telegram_id FROM staff
		 WHERE workspace_id = $1 AND active = true AND role = 'admin'
		 ORDER BY created_at
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
