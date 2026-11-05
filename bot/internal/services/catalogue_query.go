package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// This file holds the scale-aware query layer: everything that has to stay
// usable at hundreds of organisations and tens of thousands of products.
//
// The queries it replaces had three problems at that size. They loaded an
// entire table and scanned it in Go, so an organisation past the row cap was
// unreachable; they issued one query per row, so a single handler became
// hundreds of sequential round trips; and they built one unbounded string, which
// exceeds Telegram's 4096-character message limit and fails the send outright.

// CompanyQuery describes a page of organisations.
type CompanyQuery struct {
	// WorkspaceID scopes the query to one admin's tenant. Every admin handler
	// must set this; an empty value is treated as "no results" rather than
	// "all workspaces" to fail closed on lookup errors.
	WorkspaceID string
	// Search matches against name, address, TIN and invite_code.
	Search string
	// Status is one of CompanyPending/Active/Suspended, or "" for all.
	Status string
	// IncludeSuspended shows deactivated organisations. The default list is
	// active plus pending: a deactivated organisation is not what the operator
	// is working on, and hundreds of them would push the live ones off the
	// screen. The list offers a toggle that sets this.
	IncludeSuspended bool
	// ProfileIncomplete restricts the page to organisations whose guided
	// setup was started but not finished. It backs Continue setup after a
	// restart has cleared the Redis session.
	ProfileIncomplete bool
	// MissingLicense restricts the page to organisations with no licence
	// document on file. It is the replacement for the old expiry report.
	MissingLicense bool
	// HasLicense restricts the page to organisations with a licence document.
	HasLicense bool
	Offset     int
	Limit      int
}

// CompanySummary is a Company plus the counts and profile state a list row needs.
//
// The counts come from correlated subqueries rather than a join-and-group, so an
// organisation with no products or contacts still appears -- a LEFT JOIN with
// GROUP BY would have to scan every organisation to find the ones with nothing.
type CompanySummary struct {
	Company
	Status           string
	Location         string
	LicenseNumber    string
	LicenseExpiresAt *time.Time
	ProfileComplete  bool
	HasLicense       bool
	ProductCount     int
	ContactCount     int
}

// FindCompanies returns one page of organisations matching the query, with the
// total count needed to render navigation.
func (c *SupabaseClient) FindCompanies(ctx context.Context, q CompanyQuery) (Page[CompanySummary], error) {
	// Argument errors are reported before the tenant check: a caller that
	// passes contradictory filters has a bug, and silently returning an empty
	// page would hide it.
	if q.HasLicense && q.MissingLicense {
		return Page[CompanySummary]{}, errors.New("has-license and missing-license filters are mutually exclusive")
	}
	if strings.TrimSpace(q.WorkspaceID) == "" {
		return NewPage([]CompanySummary{}, 0, q.Offset, q.Limit), nil
	}

	offset, limit := NormalizePage(q.Offset, q.Limit)

	where := []string{"c.deleted_at IS NULL"}
	args := []any{}

	args = append(args, q.WorkspaceID)
	where = append(where, fmt.Sprintf("c.workspace_id = $%d", len(args)))

	if status := strings.TrimSpace(q.Status); status != "" {
		args = append(args, status)
		where = append(where, fmt.Sprintf("c.status = $%d", len(args)))
	} else if !q.IncludeSuspended {
		where = append(where, "c.status <> 'suspended'")
	}

	// Trigram-indexed (migration 007), so this stays an index lookup rather
	// than a scan as the table grows. Address and TIN are searched too: an
	// operator often has the TIN on a permit rather than the trading name.
	if search := strings.TrimSpace(q.Search); search != "" {
		args = append(args, "%"+escapeLike(search)+"%")
		where = append(where, fmt.Sprintf(
			"(c.name ILIKE $%d ESCAPE '\\'"+
				" OR c.address ILIKE $%d ESCAPE '\\' OR c.tin_number ILIKE $%d ESCAPE '\\'"+
				" OR c.invite_code ILIKE $%d ESCAPE '\\')",
			len(args), len(args), len(args), len(args)))
	}

	if q.ProfileIncomplete {
		where = append(where, "NOT COALESCE(c.profile_complete, false)")
	}
	if q.MissingLicense {
		where = append(where, "NOT EXISTS (SELECT 1 FROM media m WHERE m.company_id = c.id AND m.kind IN ('license','certificate'))")
	}
	if q.HasLicense {
		where = append(where, "EXISTS (SELECT 1 FROM media m WHERE m.company_id = c.id AND m.kind IN ('license','certificate'))")
	}

	clause := strings.Join(where, " AND ")

	var total int
	if err := c.pool.QueryRow(ctx,
		`SELECT count(*) FROM companies c WHERE `+clause, args...,
	).Scan(&total); err != nil {
		return Page[CompanySummary]{}, err
	}
	if total == 0 {
		return NewPage([]CompanySummary{}, 0, offset, limit), nil
	}

	args = append(args, limit, offset)
	query := `
		SELECT c.id, c.name, COALESCE(c.telegram_chat_id, 0), c.api_key, c.invite_code, c.created_at,
		       c.status, c.location, c.license_number, c.license_expires_at, c.profile_complete,
		       EXISTS (SELECT 1 FROM media md WHERE md.company_id = c.id AND md.kind IN ('license','certificate')),
		       (SELECT count(*) FROM medicines m  WHERE m.company_id = c.id),
		       (SELECT count(*) FROM buyers   b  WHERE b.company_id = c.id AND b.opt_in)
		  FROM companies c
		 WHERE ` + clause + `
		 ORDER BY lower(c.name), c.id
		 LIMIT $` + fmt.Sprint(len(args)-1) + ` OFFSET $` + fmt.Sprint(len(args))

	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return Page[CompanySummary]{}, err
	}
	defer rows.Close()

	out := []CompanySummary{}
	for rows.Next() {
		var s CompanySummary
		if err := rows.Scan(&s.ID, &s.Name, &s.TelegramChatID, &s.APIKey, &s.InviteCode,
			&s.CreatedAt, &s.Status, &s.Location, &s.LicenseNumber, &s.LicenseExpiresAt,
			&s.ProfileComplete, &s.HasLicense, &s.ProductCount, &s.ContactCount); err != nil {
			return Page[CompanySummary]{}, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return Page[CompanySummary]{}, err
	}
	return NewPage(out, total, offset, limit), nil
}

// GetCompanyByShortID resolves the 12-character id used in callback_data.
func (c *SupabaseClient) GetCompanyByShortID(ctx context.Context, shortID string) (*Company, error) {
	normalized := NormalizeShortID(shortID)
	if err := ValidateShortID(normalized); err != nil {
		return nil, err
	}

	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		  FROM companies
		 WHERE short_id = $1 AND deleted_at IS NULL
	`, normalized).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// GetCompanyByShortIDInWorkspace resolves a company by short ID inside one workspace.
func (c *SupabaseClient) GetCompanyByShortIDInWorkspace(ctx context.Context, workspaceID, shortID string) (*Company, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrNotFound
	}
	normalized := NormalizeShortID(shortID)
	if err := ValidateShortID(normalized); err != nil {
		return nil, err
	}

	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		  FROM companies
		 WHERE short_id = $1 AND workspace_id = $2 AND deleted_at IS NULL
	`, normalized, workspaceID).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// OrgStats is the system-wide summary for the dashboard.
//
// It replaces a loop over every organisation that loaded its medicines and
// contacts in turn, which meant reading every row in the system purely to
// count them.
type OrgStats struct {
	Companies       int
	CompaniesActive int
	Medicines       int
	Contacts        int
	Licenses        int
	MissingImage    int
}

// GetOrgStats computes the dashboard in a single round trip.
func (c *SupabaseClient) GetOrgStats(ctx context.Context) (*OrgStats, error) {
	var s OrgStats
	err := c.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM companies WHERE deleted_at IS NULL),
		  (SELECT count(*) FROM companies WHERE deleted_at IS NULL AND status = 'active'),
		  (SELECT count(*) FROM medicines),
		  (SELECT count(*) FROM buyers WHERE opt_in),
		  (SELECT count(*) FROM media WHERE kind IN ('license','certificate')),
		  (SELECT count(*) FROM medicines WHERE image_media_id IS NULL)
	`).Scan(&s.Companies, &s.CompaniesActive, &s.Medicines,
		&s.Contacts, &s.Licenses, &s.MissingImage)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// GetOrgStatsInWorkspace computes the dashboard for one workspace.
func (c *SupabaseClient) GetOrgStatsInWorkspace(ctx context.Context, workspaceID string) (*OrgStats, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return &OrgStats{}, nil
	}
	var s OrgStats
	err := c.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM companies WHERE deleted_at IS NULL AND workspace_id = $1),
		  (SELECT count(*) FROM companies WHERE deleted_at IS NULL AND status = 'active' AND workspace_id = $1),
		  (SELECT count(*) FROM medicines m JOIN companies c ON c.id = m.company_id WHERE c.workspace_id = $1),
		  (SELECT count(*) FROM buyers b JOIN companies c ON c.id = b.company_id WHERE c.workspace_id = $1 AND b.opt_in),
		  (SELECT count(*) FROM media m WHERE m.kind IN ('license','certificate') AND m.company_id IN (SELECT id FROM companies WHERE workspace_id = $1)),
		  (SELECT count(*) FROM medicines m JOIN companies c ON c.id = m.company_id WHERE c.workspace_id = $1 AND m.image_media_id IS NULL)
	`, workspaceID).Scan(&s.Companies, &s.CompaniesActive, &s.Medicines,
		&s.Contacts, &s.Licenses, &s.MissingImage)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// escapeLike neutralises the LIKE metacharacters in user input. The search term
// is already wrapped in %..%, and ILIKE would otherwise treat a typed "_" or "%"
// as a wildcard, so "100%" would match every price. Paired with ESCAPE '\'.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
