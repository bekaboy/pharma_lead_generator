package services

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// CompanyProfile is the full detail view of an organisation.
type CompanyProfile struct {
	Company
	WorkspaceID      string
	Status           string
	OrgType          string
	TINNumber        string
	Location         string
	Address          string
	Phone            string
	Email            string
	Website          string
	Description      string
	LicenseNumber    string
	LicenseType      string
	LicenseIssuedAt  *time.Time
	LicenseExpiresAt *time.Time
	LicenseMediaID   *string
	LogoMediaID      *string
	Notes            string
	ProfileComplete  bool
	PromotionsPaused bool
	ProductCount     int
	ContactCount     int
}

// LoadCompanyProfile returns one organisation with its counts resolved in a
// single query.
//
// The counts are correlated subqueries rather than separate calls per field: the
// detail view needs all of them at once, and three round trips per keystroke on
// a repeated keyboard would be wasteful.
func (c *SupabaseClient) LoadCompanyProfile(ctx context.Context, workspaceID, companyID string) (*CompanyProfile, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrNotFound
	}
	var p CompanyProfile
	err := c.pool.QueryRow(ctx, `
		SELECT co.id, co.name, COALESCE(co.telegram_chat_id, 0), co.api_key, co.invite_code, co.created_at,
		       co.workspace_id, co.status, COALESCE(co.org_type,''), COALESCE(co.tin_number,''),
		       COALESCE(co.location,''), COALESCE(co.address,''), COALESCE(co.phone,''),
		       COALESCE(co.email,''), COALESCE(co.website,''), COALESCE(co.description,''),
		       COALESCE(co.license_number,''), COALESCE(co.license_type,''),
		       co.license_issued_at, co.license_expires_at,
		       co.license_media_id::text, co.logo_media_id::text, COALESCE(co.notes,''),
		       COALESCE(co.profile_complete, false), COALESCE(co.promotions_paused, false),
		       (SELECT count(*) FROM medicines m  WHERE m.company_id = co.id),
		       (SELECT count(*) FROM buyers   b  WHERE b.company_id = co.id AND b.opt_in)
		  FROM companies co
		 WHERE co.id = $1 AND co.workspace_id = $2 AND co.deleted_at IS NULL
	`, companyID, workspaceID).Scan(&p.ID, &p.Name, &p.TelegramChatID, &p.APIKey, &p.InviteCode, &p.CreatedAt,
		&p.WorkspaceID, &p.Status, &p.OrgType, &p.TINNumber,
		&p.Location, &p.Address, &p.Phone, &p.Email, &p.Website, &p.Description,
		&p.LicenseNumber, &p.LicenseType, &p.LicenseIssuedAt, &p.LicenseExpiresAt,
		&p.LicenseMediaID, &p.LogoMediaID, &p.Notes, &p.ProfileComplete, &p.PromotionsPaused,
		&p.ProductCount, &p.ContactCount)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// Organisation kinds. The bot asks for one of these two, and the approval
// review shows it, because a wholesaler and an importer are regulated
// differently.
const (
	OrgTypeWholesale = "wholesale"
	OrgTypeImport    = "import"
	// OrgTypeDistributor is the operator's own organisation: it supplies the
	// catalogue its importers promote.
	OrgTypeDistributor = "distributor"
)

// OrgTypeOptions lists the organisation kinds offered by the wizard and the
// profile editor, excluding the empty value, which means "not recorded".
func OrgTypeOptions() []string {
	return []string{OrgTypeWholesale, OrgTypeDistributor, OrgTypeImport}
}

// ValidOrgType reports whether v is an offered organisation kind. The empty
// value is accepted so a field can be cleared while editing.
func ValidOrgType(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", OrgTypeWholesale, OrgTypeDistributor, OrgTypeImport:
		return true
	}
	return false
}

// OrgTypeLabel renders an organisation kind for a screen.
func OrgTypeLabel(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case OrgTypeWholesale:
		return "Wholesale"
	case OrgTypeDistributor:
		return "Distributor"
	case OrgTypeImport:
		return "Import"
	default:
		return "Not recorded"
	}
}

// companyProfileFields is the allowlist of columns an admin may set through
// UpdateCompanyProfile.
//
// This is an allowlist rather than interpolating the caller's keys, for the
// same reason UpdateMedicine uses one: a column name cannot be parameterised, so
// anything reaching the SQL from user input must be matched against a fixed set
// first. It also keeps callers away from id, status, deleted_at and the media
// ids, which are managed by their own operations and would otherwise be
// reachable by typo.
var companyProfileFields = map[string]string{
	"name":        "name",
	"org_type":    "org_type",
	"tin_number":  "tin_number",
	"address":     "address",
	"phone":       "phone",
	"description": "description",
	"notes":       "notes",
}

// EditableCompanyFields lists the profile fields, for building help text so the
// operator is never guessing at the accepted names.
func EditableCompanyFields() []string {
	out := make([]string, 0, len(companyProfileFields))
	for name := range companyProfileFields {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// UpdateCompanyProfile applies a partial update to one organisation.
//
// Fields absent from updates are left alone. A field set to an empty string
// clears it, which is how an operator removes a stale TIN or address.
func (c *SupabaseClient) UpdateCompanyProfile(ctx context.Context, workspaceID, companyID string, byAdmin int64, updates map[string]string) (int, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return 0, fmt.Errorf("no workspace: refusing to update an organisation outside a tenant")
	}
	if len(updates) == 0 {
		return 0, nil
	}

	// Date fields need a validation step the others do not: an unparseable date
	// would otherwise surface as a Postgres error with no indication of which
	// field was wrong.
	values := make(map[string]any, len(updates))
	for key, raw := range updates {
		column, ok := companyProfileFields[key]
		if !ok {
			return 0, fmt.Errorf("field %q cannot be edited", key)
		}
		raw = strings.TrimSpace(raw)

		if column == "license_issued_at" || column == "license_expires_at" {
			if raw == "" {
				values[column] = nil
				continue
			}
			t, err := time.Parse("2006-01-02", raw)
			if err != nil {
				return 0, fmt.Errorf("%s must be YYYY-MM-DD, got %q", key, raw)
			}
			values[column] = t
			continue
		}

		if column == "name" {
			if raw == "" {
				return 0, fmt.Errorf("name cannot be empty")
			}
			if len(raw) > 120 {
				return 0, fmt.Errorf("name is too long (max 120 characters)")
			}
		}

		if column == "org_type" {
			raw = strings.ToLower(raw)
			if !ValidOrgType(raw) {
				return 0, fmt.Errorf("org_type must be wholesale or import, got %q", raw)
			}
		}

		if column == "tin_number" && len(raw) > 40 {
			return 0, fmt.Errorf("tin_number is too long (max 40 characters)")
		}
		values[column] = raw
	}

	// Deterministic column order so the generated SQL is stable and testable.
	columns := make([]string, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	sort.Strings(columns)

	setClause := make([]string, 0, len(columns))
	args := []any{companyID, workspaceID}
	for i, column := range columns {
		args = append(args, values[column])
		setClause = append(setClause, fmt.Sprintf("%s = $%d", column, i+3))
	}

	query := "UPDATE companies SET " + strings.Join(setClause, ", ") +
		" WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL"
	tag, err := c.pool.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrNotFound
	}

	c.audit(ctx, byAdmin, "company.update", "companies", companyID, map[string]any{
		"fields": strings.Join(columns, ","),
	})
	return int(tag.RowsAffected()), nil
}

// ResolveCompany accepts whatever identifier the operator has -- a short id, a
// full uuid, or an invite code -- and returns the organisation.
//
// Accepting all three matters because the short id is what inline buttons carry,
// while an invite code is what an older message or a printed note would contain,
// and there is no reason to make the operator remember which is which.
func (c *SupabaseClient) ResolveCompany(ctx context.Context, workspaceID, ref string) (*Company, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.TrimSpace(workspaceID) == "" {
		return nil, ErrNotFound
	}

	normalized := NormalizeShortID(ref)
	if normalized == strings.ToLower(ref) || len(normalized) >= ShortIDLength {
		if comp, err := c.GetCompanyByShortIDInWorkspace(ctx, workspaceID, normalized); err == nil {
			return comp, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}

	// Fall back to a direct uuid match, which GetCompanyByShortID will not find
	// because the short id is only the first 12 characters.
	if len(normalized) == 32 {
		comp, err := c.GetCompanyByID(ctx, workspaceID, strings.TrimSpace(ref))
		if err == nil {
			return comp, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}

	return c.GetCompanyByInviteCodeInWorkspace(ctx, workspaceID, ref)
}

// GetCompanyByInviteCodeInWorkspace resolves an organisation by invite code inside one workspace.
func (c *SupabaseClient) GetCompanyByInviteCodeInWorkspace(ctx context.Context, workspaceID, code string) (*Company, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrNotFound
	}
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		FROM companies WHERE invite_code = $1 AND workspace_id = $2 AND deleted_at IS NULL
	`, strings.ToUpper(strings.TrimSpace(code)), workspaceID).Scan(&comp.ID, &comp.Name,
		&comp.TelegramChatID, &comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// ResolveCompanyInWorkspace resolves a reference inside one workspace.
//
// This is the tenant-scoped version used by admin handlers: a short ID, UUID or
// invite code from another workspace must resolve to "not found" so an admin
// can never accidentally operate on another tenant's data.
func (c *SupabaseClient) ResolveCompanyInWorkspace(ctx context.Context, workspaceID, ref string) (*Company, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.TrimSpace(workspaceID) == "" {
		return nil, ErrNotFound
	}

	normalized := NormalizeShortID(ref)
	if normalized == strings.ToLower(ref) || len(normalized) >= ShortIDLength {
		if comp, err := c.GetCompanyByShortIDInWorkspace(ctx, workspaceID, normalized); err == nil {
			return comp, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}

	// Fall back to a direct uuid match.
	if len(normalized) == 32 {
		comp, err := c.GetCompanyByID(ctx, workspaceID, strings.TrimSpace(ref))
		if err == nil {
			return comp, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}

	return c.GetCompanyByInviteCodeInWorkspace(ctx, workspaceID, ref)
}

// inviteAlphabet avoids vowels so a code cannot spell a word, and omits the
// glyph pairs that are easy to confuse when a code is read aloud or copied from
// a screenshot: 0/O, 1/I/L, 5/S, 8/B and 2/Z. That leaves 24 characters, so
// 22^8 is still roughly 3.5e10 distinct codes.
const inviteAlphabet = "BCDFGHJKLMNPQRTVWXYZ34679"

// GenerateInviteCode returns a random, human-transcribable invite code.
func GenerateInviteCode(n int) (string, error) {
	if n <= 0 {
		n = 8
	}
	max := big.NewInt(int64(len(inviteAlphabet)))

	out := make([]byte, n)
	for i := range out {
		idx, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate invite code: %w", err)
		}
		out[i] = inviteAlphabet[idx.Int64()]
	}
	return string(out), nil
}

// CreateCompanyForAdmin creates an organisation.
//
// CreateCompany (the original path) leaves invite_code empty because it expects
// the owner to bind a chat first; this variant issues a code immediately so the
// organisation is addressable the moment it is created, which is what an
// admin-driven workflow needs.
func (c *SupabaseClient) CreateCompanyForAdmin(ctx context.Context, workspaceID, name string, byAdmin int64) (*Company, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		// companies.workspace_id is NOT NULL with no default. Without this
		// guard the insert fails with SQLSTATE 23502, which names a column
		// rather than the missing tenant and is not actionable for an operator.
		return nil, fmt.Errorf("no workspace: refusing to create an organisation outside a tenant")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("company name is required")
	}
	if len(name) > 120 {
		return nil, fmt.Errorf("company name is too long (max 120 characters)")
	}

	// A duplicate name is almost always the same distributor entered twice, so
	// it is rejected rather than silently creating two orgs the operator then
	// has to tell apart. The comparison is case-insensitive and scoped to the
	// workspace: two admins may legitimately have a distributor with the same
	// name, and idx_companies_workspace_name allows it.
	var existingID string
	err := c.pool.QueryRow(ctx, `
		SELECT id FROM companies
		 WHERE lower(btrim(name)) = lower($1)
		   AND workspace_id = $2
		   AND deleted_at IS NULL
		 LIMIT 1
	`, name, workspaceID).Scan(&existingID)
	if err == nil {
		return nil, fmt.Errorf("an organisation named %q already exists (%s)", name, existingID)
	}
	if !errors.Is(err, errNoRowsSentinel) {
		return nil, err
	}

	// Retry on the (very unlikely) code collision rather than failing the
	// create; the unique index is the authority, so a conflict means try again.
	var comp Company
	for attempt := 0; attempt < 5; attempt++ {
		code, err := GenerateInviteCode(8)
		if err != nil {
			return nil, err
		}
		// telegram_chat_id is left NULL rather than 0 for an unbound
		// organisation. The live table carries a UNIQUE constraint on that
		// column, so inserting 0 meant every admin-created organisation
		// collided with the previous one and the second org could not be
		// created at all. Postgres allows any number of NULLs in a unique
		// index, and GetCompanyForChat matches on the id, so an unbound
		// organisation is invisible to that lookup either way.
		err = c.pool.QueryRow(ctx, `
			INSERT INTO companies (name, telegram_chat_id, invite_code, notes, status, workspace_id)
			VALUES ($1, NULL, $2, '', $3, $4)
			RETURNING id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		`, name, code, CompanyPending, workspaceID).Scan(
			&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
		if err == nil {
			break
		}
		if !isUniqueViolation(err) {
			return nil, err
		}
		comp = Company{}
	}
	if comp.ID == "" {
		// The old message blamed the invite code for what was a collision on
		// another column, which sent the operator looking in the wrong place.
		return nil, fmt.Errorf("could not create the organisation after 5 attempts; " +
			"a field already in use may be duplicated")
	}

	c.audit(ctx, byAdmin, "company.create", "companies", comp.ID, map[string]any{
		"name": name, "invite_code": comp.InviteCode,
	})
	return &comp, nil
}

// isUniqueViolation reports whether err is a Postgres unique-constraint failure.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}

// ParseIntDefault parses s, falling back to def when it is empty or malformed.
// Used for operator-supplied numeric arguments such as a page number.
func ParseIntDefault(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

// ParsePrice parses a price argument, tolerating a thousands separator and a
// currency prefix. It returns 0 rather than an error because the caller
// validates the result through the same bounds check the database enforces.
func ParsePrice(s string) float64 {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "ETB")
	s = strings.TrimPrefix(s, "etb")
	s = strings.ReplaceAll(s, ",", "")
	s = strings.TrimSpace(s)
	v, _ := strconv.ParseFloat(s, 64)
	return v
}
